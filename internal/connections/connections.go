// Package connections keeps the saved server connections in
// connections.toml. The file never contains passwords; those live in the
// secrets package under SecretKey(id).
package connections

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// Protocol is the file transfer protocol of a connection.
type Protocol string

// The supported protocols.
const (
	SFTP Protocol = "sftp"
	FTP  Protocol = "ftp"
	FTPS Protocol = "ftps"
	SMB  Protocol = "smb"
	// WebDAV is WebDAV over http, WebDAVS over https. The start directory is
	// the URL path of the collection that is shown as "/".
	WebDAV  Protocol = "webdav"
	WebDAVS Protocol = "webdavs"
)

// Auth is how a connection logs in.
type Auth string

// The supported login methods; key files are only available for SFTP.
const (
	AuthPassword Auth = "password"
	AuthKey      Auth = "key"
)

// Connection is one saved server.
type Connection struct {
	ID       string   `toml:"id"`
	Name     string   `toml:"name"`
	Protocol Protocol `toml:"protocol"`
	Host     string   `toml:"host"`
	Port     int      `toml:"port"`
	User     string   `toml:"user"`
	StartDir string   `toml:"start_dir,omitempty"`
	Auth     Auth     `toml:"auth"`
	KeyFile  string   `toml:"key_file,omitempty"`
	// SFTPCommand is run on the server instead of the normal SFTP subsystem,
	// for example "sudo -n /usr/lib/openssh/sftp-server" to browse as root.
	SFTPCommand string `toml:"sftp_command,omitempty"`
	// TrustedCert is the SHA-256 fingerprint of an FTPS certificate the user
	// accepted although it could not be verified.
	TrustedCert string `toml:"trusted_cert,omitempty"`
}

// DefaultPort returns the standard port of a protocol.
func DefaultPort(p Protocol) int {
	switch p {
	case SFTP:
		return 22
	case SMB:
		return 445
	case WebDAV:
		return 80
	case WebDAVS:
		return 443
	}
	return 21
}

// SecretKey is the key under which the password or key passphrase of the
// connection is kept in the secret store.
func (c Connection) SecretKey() string { return "conn:" + c.ID }

// EffectivePort is the port to connect to, the default one when none is set.
func (c Connection) EffectivePort() int {
	if c.Port == 0 {
		return DefaultPort(c.Protocol)
	}
	return c.Port
}

// SMBTarget splits the start directory of an SMB connection into the share
// and the directory inside it: "data/projects" is share "data", directory
// "/projects".
func (c Connection) SMBTarget() (share, dir string) {
	rest := strings.Trim(strings.ReplaceAll(c.StartDir, "\\", "/"), "/")
	share, rest, _ = strings.Cut(rest, "/")
	return share, "/" + rest
}

// SMBUser splits the user name of an SMB connection: "DOMAIN\user" has the
// domain DOMAIN.
func (c Connection) SMBUser() (domain, user string) {
	if i := strings.IndexByte(c.User, '\\'); i >= 0 {
		return c.User[:i], c.User[i+1:]
	}
	return "", c.User
}

// IsDAV reports whether the connection is WebDAV, with or without TLS.
func (c Connection) IsDAV() bool { return c.Protocol == WebDAV || c.Protocol == WebDAVS }

// Label names the connection for display and for finding it again from an
// open file system: user@host, with the share for SMB.
func (c Connection) Label() string {
	if c.Protocol == SMB {
		share, _ := c.SMBTarget()
		_, user := c.SMBUser()
		return user + "@" + c.Host + "/" + share
	}
	return c.User + "@" + c.Host
}

// Validate checks that the connection can be used.
func (c Connection) Validate() error {
	switch c.Protocol {
	case SFTP, FTP, FTPS, SMB, WebDAV, WebDAVS:
	default:
		return fmt.Errorf("unknown protocol %q", c.Protocol)
	}
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("no name given")
	}
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("no host given")
	}
	if c.Protocol == SMB {
		if share, _ := c.SMBTarget(); share == "" {
			return errors.New("no share given (start directory: share/folder)")
		}
	}
	if c.SFTPCommand != "" && c.Protocol != SFTP {
		return errors.New("an SFTP command is only possible with SFTP")
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("port %d is out of range", c.Port)
	}
	switch c.Auth {
	case AuthPassword, "":
	case AuthKey:
		if c.Protocol != SFTP {
			return errors.New("key files are only possible with SFTP")
		}
		if strings.TrimSpace(c.KeyFile) == "" {
			return errors.New("no key file given")
		}
	default:
		return fmt.Errorf("unknown login method %q", c.Auth)
	}
	return nil
}

// ErrNotFound is returned for an unknown connection id.
var ErrNotFound = errors.New("connection not found")

// ErrDuplicateName is returned when another connection has the same name.
var ErrDuplicateName = errors.New("a connection with this name exists already")

type fileData struct {
	Connection []Connection `toml:"connection"`
}

// Store is the list of saved connections, backed by a file.
type Store struct {
	path string

	mu    sync.Mutex
	conns []Connection
}

// Load reads the file. A missing file is an empty list; a damaged file is an
// error, and the file itself is left untouched.
func Load(path string) (*Store, error) {
	s := &Store{path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("read connections: %w", err)
	}
	var data fileData
	if err := toml.Unmarshal(raw, &data); err != nil {
		return s, fmt.Errorf("parse %s: %w", path, err)
	}
	s.conns = data.Connection
	s.sortLocked()
	return s, nil
}

func (s *Store) sortLocked() {
	sort.SliceStable(s.conns, func(i, j int) bool {
		return strings.ToLower(s.conns[i].Name) < strings.ToLower(s.conns[j].Name)
	})
}

// List returns a copy of the connections, sorted by name.
func (s *Store) List() []Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Connection(nil), s.conns...)
}

// Get returns the connection with the id.
func (s *Store) Get(id string) (Connection, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		if c.ID == id {
			return c, nil
		}
	}
	return Connection{}, ErrNotFound
}

// Save adds a connection, or replaces the one with the same id. A connection
// without id gets a new one. It returns the stored connection.
func (s *Store) Save(c Connection) (Connection, error) {
	if c.Auth == "" {
		c.Auth = AuthPassword
	}
	c.Name = strings.TrimSpace(c.Name)
	c.Host = strings.TrimSpace(c.Host)
	if err := c.Validate(); err != nil {
		return Connection{}, fmt.Errorf("invalid connection: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.conns {
		if other.ID != c.ID && strings.EqualFold(other.Name, c.Name) {
			return Connection{}, ErrDuplicateName
		}
	}
	old := append([]Connection(nil), s.conns...)
	if c.ID == "" {
		id, err := newID()
		if err != nil {
			return Connection{}, err
		}
		c.ID = id
		s.conns = append(s.conns, c)
	} else {
		found := false
		for i := range s.conns {
			if s.conns[i].ID == c.ID {
				s.conns[i], found = c, true
			}
		}
		if !found {
			s.conns = append(s.conns, c)
		}
	}
	s.sortLocked()
	if err := s.saveLocked(); err != nil {
		s.conns = old
		return Connection{}, err
	}
	return c, nil
}

// Delete removes a connection.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := append([]Connection(nil), s.conns...)
	for i, c := range s.conns {
		if c.ID == id {
			s.conns = append(s.conns[:i:i], s.conns[i+1:]...)
			if err := s.saveLocked(); err != nil {
				s.conns = old
				return err
			}
			return nil
		}
	}
	return ErrNotFound
}

// Duplicate stores a copy of a connection under a new id and a free name
// ("name copy", "name copy 2", …). The suffix is given by the caller so that
// it can be translated. Secrets are not copied; the caller does that.
func (s *Store) Duplicate(id, suffix string) (Connection, error) {
	orig, err := s.Get(id)
	if err != nil {
		return Connection{}, err
	}
	taken := map[string]bool{}
	for _, c := range s.List() {
		taken[strings.ToLower(c.Name)] = true
	}
	name := orig.Name + " " + suffix
	for n := 2; taken[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s %s %d", orig.Name, suffix, n)
	}
	cp := orig
	cp.ID, cp.Name = "", name
	return s.Save(cp)
}

func (s *Store) saveLocked() error {
	raw, err := toml.Marshal(fileData{Connection: s.conns})
	if err != nil {
		return fmt.Errorf("encode connections: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".connections-*")
	if err != nil {
		return fmt.Errorf("write connections: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, fs.ErrPermission) {
		_ = tmp.Close()
		return fmt.Errorf("set permissions of connections file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write connections: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write connections: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("replace connections file: %w", err)
	}
	return nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("create connection id: %w", err)
	}
	return hex.EncodeToString(b), nil
}
