package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hirochachacha/go-smb2"
)

// SMBConfig describes a connection to one share of an SMB (Windows, Samba)
// server. The password is only used for the login and never appears in errors
// or logs.
type SMBConfig struct {
	Host     string
	Port     int // 0 means 445
	User     string
	Password string
	Domain   string
	Share    string
	// Timeout limits the connect and the login; 0 means 15 seconds.
	Timeout time.Duration
}

// SMB is a share of an SMB server as a file system. Paths look like those of
// the other remote file systems: "/" is the top of the share.
type SMB struct {
	label string
	id    string

	mu      sync.Mutex
	closed  bool
	conn    net.Conn
	session *smb2.Session
	share   *smb2.Share
}

// NTSTATUS codes that mean "no such file".
const (
	ntObjectNameNotFound = 0xC0000034
	ntObjectPathNotFound = 0xC000003A
)

// DialSMB connects, logs in and opens the share.
func DialSMB(ctx context.Context, cfg SMBConfig) (*SMB, error) {
	if cfg.Share == "" {
		return nil, errors.New("no share given")
	}
	port := cfg.Port
	if port == 0 {
		port = 445
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var nd net.Dialer
	conn, err := nd.DialContext(dialCtx, "tcp", net.JoinHostPort(cfg.Host, strconv.Itoa(port)))
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", cfg.Host, err)
	}
	d := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: cfg.User, Password: cfg.Password, Domain: cfg.Domain}}
	session, err := d.DialContext(dialCtx, conn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("log in to %s: %w", cfg.Host, scrubSMB(err, cfg.Password))
	}
	share, err := session.Mount(cfg.Share)
	if err != nil {
		_ = session.Logoff()
		_ = conn.Close()
		return nil, fmt.Errorf("open share %q on %s: %w", cfg.Share, cfg.Host, mapSMBError(err))
	}
	return &SMB{
		label: cfg.User + "@" + cfg.Host + "/" + cfg.Share,
		id:    "smb:" + cfg.User + "@" + net.JoinHostPort(cfg.Host, strconv.Itoa(port)) + "/" + cfg.Share,
		conn:  conn, session: session, share: share,
	}, nil
}

// scrubSMB makes sure that a password never ends up in an error message.
func scrubSMB(err error, password string) error {
	if password == "" || !strings.Contains(err.Error(), password) {
		return err
	}
	return errors.New(strings.ReplaceAll(err.Error(), password, "***"))
}

// mapSMBError turns the server's "not found" status into fs.ErrNotExist.
func mapSMBError(err error) error {
	if err == nil || errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var re *smb2.ResponseError
	if errors.As(err, &re) && (re.Code == ntObjectNameNotFound || re.Code == ntObjectPathNotFound) {
		return fmt.Errorf("%w (%v)", fs.ErrNotExist, err)
	}
	return err
}

// rel turns a path of this file system into one that go-smb2 accepts: no
// leading slash, and "" for the top of the share.
func smbRel(p string) string {
	c := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
	return c
}

// IsRemote implements Remote.
func (*SMB) IsRemote() bool { return true }

// Label implements Labeler.
func (s *SMB) Label() string { return s.label }

// ID implements FS.
func (s *SMB) ID() string { return s.id }

func (s *SMB) usable() (*smb2.Share, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("the SMB connection is closed")
	}
	return s.share, nil
}

// Close ends the session.
func (s *SMB) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	var first error
	if err := s.share.Umount(); err != nil {
		first = err
	}
	if err := s.session.Logoff(); err != nil && first == nil {
		first = err
	}
	if err := s.conn.Close(); err != nil && first == nil && !errors.Is(err, net.ErrClosed) {
		first = err
	}
	if first != nil {
		return fmt.Errorf("close SMB connection: %w", first)
	}
	return nil
}

func entryFromSMB(info fs.FileInfo) Entry {
	mode := info.Mode()
	return Entry{
		Name: info.Name(), Size: info.Size(), ModTime: info.ModTime(), Mode: mode,
		IsDir: info.IsDir(), IsSymlink: mode&fs.ModeSymlink != 0,
	}
}

// List implements FS.
func (s *SMB) List(dir string) ([]Entry, error) {
	share, err := s.usable()
	if err != nil {
		return nil, err
	}
	infos, err := share.ReadDir(smbRel(dir))
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, mapSMBError(err))
	}
	out := make([]Entry, 0, len(infos))
	for _, info := range infos {
		if info.Name() == "." || info.Name() == ".." {
			continue
		}
		out = append(out, entryFromSMB(info))
	}
	return out, nil
}

// Stat implements FS.
func (s *SMB) Stat(p string) (Entry, error) {
	share, err := s.usable()
	if err != nil {
		return Entry{}, err
	}
	info, err := share.Lstat(smbRel(p))
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", p, mapSMBError(err))
	}
	e := entryFromSMB(info)
	if p == "/" || smbRel(p) == "" {
		e.Name = "/"
	}
	return e, nil
}

// Open implements FS.
func (s *SMB) Open(p string) (io.ReadCloser, error) {
	share, err := s.usable()
	if err != nil {
		return nil, err
	}
	f, err := share.Open(smbRel(p))
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, mapSMBError(err))
	}
	return f, nil
}

// Create implements FS. SMB has no permission bits to set.
func (s *SMB) Create(p string, _ fs.FileMode) (io.WriteCloser, error) {
	share, err := s.usable()
	if err != nil {
		return nil, err
	}
	f, err := share.Create(smbRel(p))
	if err != nil {
		return nil, fmt.Errorf("create %q: %w", p, mapSMBError(err))
	}
	return f, nil
}

// Mkdir implements FS.
func (s *SMB) Mkdir(p string, perm fs.FileMode) error {
	share, err := s.usable()
	if err != nil {
		return err
	}
	if err := share.Mkdir(smbRel(p), perm); err != nil {
		return fmt.Errorf("create directory %q: %w", p, mapSMBError(err))
	}
	return nil
}

// Remove implements FS.
func (s *SMB) Remove(p string) error {
	share, err := s.usable()
	if err != nil {
		return err
	}
	if err := share.Remove(smbRel(p)); err != nil {
		return fmt.Errorf("remove %q: %w", p, mapSMBError(err))
	}
	return nil
}

// Rename implements FS.
func (s *SMB) Rename(oldPath, newPath string) error {
	share, err := s.usable()
	if err != nil {
		return err
	}
	if err := share.Rename(smbRel(oldPath), smbRel(newPath)); err != nil {
		return fmt.Errorf("rename %q: %w", oldPath, mapSMBError(err))
	}
	return nil
}

// Join implements FS.
func (*SMB) Join(elem ...string) string { return path.Join(elem...) }

// Parent implements FS.
func (*SMB) Parent(p string) string { return path.Dir(p) }

// IsAbs implements FS.
func (*SMB) IsAbs(p string) bool { return path.IsAbs(p) }

// Home implements FS: the top of the share.
func (*SMB) Home() (string, error) { return "/", nil }
