package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Remote is implemented by file systems that reach their files over a
// network. The user interface loads such file systems in the background.
type Remote interface {
	IsRemote() bool
}

// Labeler is implemented by file systems that have a name for display, for
// example user@host.
type Labeler interface {
	Label() string
}

// SFTPConfig describes an SFTP connection. Secrets are only used for the
// handshake and never appear in errors or logs.
type SFTPConfig struct {
	Host string
	Port int // 0 means 22
	User string

	// Password is used for password and keyboard-interactive login.
	Password string
	// KeyFile is the path of a private key; it is tried in addition to the
	// password when set.
	KeyFile string
	// Command, when set, is run on the server and talks the SFTP protocol on
	// its input and output, instead of requesting the "sftp" subsystem. It
	// allows "sudo -n /usr/lib/openssh/sftp-server" to work as root.
	Command string
	// AskPassphrase is called when the key file is encrypted.
	AskPassphrase func(keyFile string) (passphrase string, ok bool)

	// KnownHosts is the known_hosts file; Confirm decides about unknown hosts.
	KnownHosts string
	Confirm    Confirm

	// DialTimeout limits establishing the TCP connection; 0 means 15 seconds.
	DialTimeout time.Duration
}

// SFTP is a file system on a remote server, reached over SSH.
type SFTP struct {
	ssh     *ssh.Client
	session *ssh.Session // only when a command serves SFTP
	client  *sftp.Client
	id      string
	label   string

	users, groups idNames // names of ids, read from the server when needed
}

// DialSFTP connects, verifies the host key, logs in and opens the SFTP
// subsystem. Cancelling ctx aborts a connection attempt that is under way.
func DialSFTP(ctx context.Context, cfg SFTPConfig) (*SFTP, error) {
	if cfg.Host == "" {
		return nil, errors.New("no host given")
	}
	if cfg.User == "" {
		return nil, errors.New("no user given")
	}
	port := cfg.Port
	if port == 0 {
		port = 22
	}
	methods, err := authMethods(cfg)
	if err != nil {
		return nil, err
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            methods,
		HostKeyCallback: HostKeyCallback(cfg.KnownHosts, cfg.Confirm),
	}

	timeout := cfg.DialTimeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", addr, err)
	}

	// The handshake can wait for the user (host key question), so it has no
	// deadline of its own; cancelling the context closes the connection.
	handshakeDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-handshakeDone:
		}
	}()
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, sshCfg)
	close(handshakeDone)
	if err != nil {
		_ = conn.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("log in to %s: %w", addr, err)
	}
	sshClient := ssh.NewClient(sshConn, chans, reqs)

	client, session, err := startSFTP(sshClient, cfg.Command)
	if err != nil {
		_ = sshClient.Close()
		return nil, fmt.Errorf("start SFTP on %s: %w", addr, err)
	}
	return &SFTP{
		ssh:     sshClient,
		session: session,
		client:  client,
		id:      "sftp:" + cfg.User + "@" + addr,
		label:   cfg.User + "@" + cfg.Host,
	}, nil
}

// startSFTP opens the SFTP subsystem, or runs command when one is given. The
// session is nil for the subsystem.
func startSFTP(c *ssh.Client, command string) (*sftp.Client, *ssh.Session, error) {
	if command == "" {
		client, err := sftp.NewClient(c)
		return client, nil, err
	}
	session, err := c.NewSession()
	if err != nil {
		return nil, nil, fmt.Errorf("open session: %w", err)
	}
	fail := func(err error) (*sftp.Client, *ssh.Session, error) {
		_ = session.Close()
		return nil, nil, err
	}
	in, err := session.StdinPipe()
	if err != nil {
		return fail(fmt.Errorf("connect to command input: %w", err))
	}
	out, err := session.StdoutPipe()
	if err != nil {
		return fail(fmt.Errorf("connect to command output: %w", err))
	}
	var stderr limitedBuffer
	session.Stderr = &stderr
	if err := session.Start(command); err != nil {
		return fail(fmt.Errorf("run %q: %w", command, err))
	}
	client, err := sftp.NewClientPipe(out, in)
	if err != nil {
		// Give the command a moment to finish so its error message is complete.
		waited := make(chan struct{})
		go func() {
			_ = session.Wait()
			close(waited)
		}()
		select {
		case <-waited:
		case <-time.After(2 * time.Second):
		}
		_ = session.Close()
		if msg := stderr.String(); msg != "" {
			return nil, nil, fmt.Errorf("%w (server says: %s)", err, msg)
		}
		return nil, nil, err
	}
	return client, session, nil
}

// limitedBuffer keeps the first few hundred bytes a command writes to its
// error output, enough to explain why it failed.
type limitedBuffer struct {
	mu  sync.Mutex
	buf []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := 400 - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func authMethods(cfg SFTPConfig) ([]ssh.AuthMethod, error) {
	var methods []ssh.AuthMethod
	if cfg.KeyFile != "" {
		signer, err := loadSigner(cfg.KeyFile, cfg.AskPassphrase)
		if err != nil {
			return nil, err
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if cfg.Password != "" {
		methods = append(methods, ssh.Password(cfg.Password))
		// Many servers offer passwords only through keyboard-interactive.
		methods = append(methods, ssh.KeyboardInteractive(
			func(_, _ string, questions []string, _ []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range answers {
					answers[i] = cfg.Password
				}
				return answers, nil
			}))
	}
	if len(methods) == 0 {
		return nil, errors.New("no password and no key file given")
	}
	return methods, nil
}

func loadSigner(keyFile string, ask func(string) (string, bool)) (ssh.Signer, error) {
	pem, err := os.ReadFile(keyFile)
	if err != nil {
		return nil, fmt.Errorf("read key file %q: %w", keyFile, err)
	}
	signer, err := ssh.ParsePrivateKey(pem)
	if err == nil {
		return signer, nil
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		return nil, fmt.Errorf("parse key file %q: %w", keyFile, err)
	}
	if ask == nil {
		return nil, fmt.Errorf("key file %q is encrypted and no passphrase is available", keyFile)
	}
	passphrase, ok := ask(keyFile)
	if !ok {
		return nil, ErrCancelled
	}
	signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
	if err != nil {
		return nil, fmt.Errorf("decrypt key file %q: %w", keyFile, err)
	}
	return signer, nil
}

// Close ends the SFTP session and the SSH connection.
func (s *SFTP) Close() error {
	cerr := s.client.Close()
	if s.session != nil {
		_ = s.session.Close()
	}
	serr := s.ssh.Close()
	if cerr != nil {
		return fmt.Errorf("close SFTP session: %w", cerr)
	}
	if serr != nil {
		return fmt.Errorf("close SSH connection: %w", serr)
	}
	return nil
}

// IsRemote implements Remote.
func (*SFTP) IsRemote() bool { return true }

// Label implements Labeler.
func (s *SFTP) Label() string { return s.label }

// ID implements FS.
func (s *SFTP) ID() string { return s.id }

// List implements FS.
func (s *SFTP) List(dir string) ([]Entry, error) {
	infos, err := s.client.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, err)
	}
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		entries = append(entries, s.entryFromInfo(path.Join(dir, info.Name()), info))
	}
	return entries, nil
}

// Stat implements FS.
func (s *SFTP) Stat(p string) (Entry, error) {
	info, err := s.client.Lstat(p)
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", p, err)
	}
	return s.entryFromInfo(p, info), nil
}

func (s *SFTP) entryFromInfo(fullPath string, info os.FileInfo) Entry {
	e := Entry{
		Name:    info.Name(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    info.Mode(),
		IsDir:   info.IsDir(),
	}
	if st, ok := info.Sys().(*sftp.FileStat); ok {
		e.UID, e.GID, e.HasOwner = int(st.UID), int(st.GID), true
	}
	if info.Mode()&os.ModeSymlink != 0 {
		e.IsSymlink = true
		if target, err := s.client.Stat(fullPath); err == nil {
			e.IsDir = target.IsDir()
		}
	}
	return e
}

// Open implements FS.
func (s *SFTP) Open(p string) (io.ReadCloser, error) {
	f, err := s.client.Open(p)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, err)
	}
	return f, nil
}

// Create implements FS. Servers that refuse to change permissions still get
// the file; any other failure to set them is an error.
func (s *SFTP) Create(p string, perm fs.FileMode) (io.WriteCloser, error) {
	f, err := s.client.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, fmt.Errorf("create %q: %w", p, err)
	}
	if err := s.client.Chmod(p, perm); err != nil && !permissionsNotSupported(err) {
		_ = f.Close()
		return nil, fmt.Errorf("set permissions of %q: %w", p, err)
	}
	return f, nil
}

// permissionsNotSupported reports whether the server refuses chmod in
// general, as SFTP-only and chrooted accounts often do.
func permissionsNotSupported(err error) bool {
	var status *sftp.StatusError
	if !errors.As(err, &status) {
		return false
	}
	code := status.FxCode()
	return code == sftp.ErrSSHFxOpUnsupported || code == sftp.ErrSSHFxPermissionDenied
}

// Mkdir implements FS.
func (s *SFTP) Mkdir(p string, _ fs.FileMode) error {
	if err := s.client.Mkdir(p); err != nil {
		return fmt.Errorf("create directory %q: %w", p, err)
	}
	return nil
}

// Remove implements FS.
func (s *SFTP) Remove(p string) error {
	if err := s.client.Remove(p); err != nil {
		return fmt.Errorf("remove %q: %w", p, err)
	}
	return nil
}

// Rename implements FS. It replaces an existing target where the server
// supports POSIX rename.
func (s *SFTP) Rename(oldPath, newPath string) error {
	var err error
	if _, ok := s.client.HasExtension("posix-rename@openssh.com"); ok {
		err = s.client.PosixRename(oldPath, newPath)
	} else {
		err = s.client.Rename(oldPath, newPath)
	}
	if err != nil {
		return fmt.Errorf("rename %q to %q: %w", oldPath, newPath, err)
	}
	return nil
}

// Join implements FS.
func (*SFTP) Join(elem ...string) string { return path.Join(elem...) }

// Parent implements FS.
func (*SFTP) Parent(p string) string { return path.Dir(p) }

// IsAbs implements FS.
func (*SFTP) IsAbs(p string) bool { return path.IsAbs(p) }

// Home implements FS: the directory the server puts the user in after login.
func (s *SFTP) Home() (string, error) {
	dir, err := s.client.Getwd()
	if err != nil {
		return "", fmt.Errorf("determine remote home directory: %w", err)
	}
	return dir, nil
}
