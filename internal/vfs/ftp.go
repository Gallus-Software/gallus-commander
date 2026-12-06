package vfs

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"path"
	"strconv"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"
)

// TLSMode says how an FTP connection is encrypted.
type TLSMode int

// The FTP encryption modes.
const (
	// TLSNone is plain FTP: passwords and data cross the network in clear.
	TLSNone TLSMode = iota
	// TLSExplicit upgrades the control connection with AUTH TLS (FTPES).
	TLSExplicit
	// TLSImplicit starts TLS right away, usually on port 990.
	TLSImplicit
)

// ErrCertRejected is returned when the server certificate is not trusted.
var ErrCertRejected = errors.New("server certificate not trusted")

// CertInfo describes a certificate that could not be verified.
type CertInfo struct {
	Host        string
	Fingerprint string
	// Reason says why verification failed, for example an unknown authority.
	Reason error
}

// CertFingerprint returns the SHA-256 fingerprint of a certificate in the
// form "SHA256:<base64>", the same style as for SSH host keys.
func CertFingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// FTPConfig describes an FTP or FTPS connection. The password stays in memory
// because more connections are opened while the file system is in use; it
// never appears in errors or logs.
type FTPConfig struct {
	Host     string
	Port     int // 0 means 21
	User     string
	Password string
	TLS      TLSMode

	// TrustedCert is a fingerprint the user accepted earlier; a certificate
	// with it is accepted without verification.
	TrustedCert string
	// ConfirmCert decides about a certificate that fails verification. Without
	// it such certificates are refused.
	ConfirmCert func(CertInfo) bool
	// RootCAs replaces the system roots when set (used by tests).
	RootCAs *x509.CertPool

	// DialTimeout limits establishing one connection; 0 means 15 seconds.
	DialTimeout time.Duration
	// MaxConns bounds the parallel connections; 0 means 4.
	MaxConns int
}

// FTP is a file system on an FTP or FTPS server. A single FTP control
// connection handles one command at a time, so a small pool of connections
// lets the panel list a directory while a file transfers.
type FTP struct {
	cfg   FTPConfig
	id    string
	label string
	home  string
	slots chan struct{} // one token per connection that may be open

	mu       sync.Mutex
	idle     []*ftp.ServerConn
	closed   bool
	accepted string // fingerprint accepted during this session
}

// DialFTP connects, logs in and returns the file system. Cancelling ctx aborts
// a connection attempt that is under way.
func DialFTP(ctx context.Context, cfg FTPConfig) (*FTP, error) {
	if cfg.Host == "" {
		return nil, errors.New("no host given")
	}
	if cfg.Port == 0 {
		cfg.Port = 21
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 4
	}
	scheme := "ftp"
	if cfg.TLS != TLSNone {
		scheme = "ftps"
	}
	f := &FTP{
		cfg:   cfg,
		id:    scheme + ":" + cfg.User + "@" + net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		label: cfg.User + "@" + cfg.Host,
		slots: make(chan struct{}, cfg.MaxConns),
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return nil, err
	}
	home, err := conn.CurrentDir()
	if err != nil {
		_ = conn.Quit()
		return nil, fmt.Errorf("determine remote home directory: %w", mapFTPError(err))
	}
	f.home = home
	f.idle = append(f.idle, conn)
	return f, nil
}

// AcceptedCert returns the fingerprint of a certificate the user accepted
// although it could not be verified, or "". The caller may remember it.
func (f *FTP) AcceptedCert() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.accepted
}

func (f *FTP) tlsConfig() *tls.Config {
	return &tls.Config{
		ServerName: f.cfg.Host,
		MinVersion: tls.VersionTLS12,
		// Verification is done by verifyCert, which can ask the user.
		InsecureSkipVerify: true, //nolint:gosec // see verifyCert
		VerifyConnection:   f.verifyCert,
		// Many servers require the data connection to resume the session.
		ClientSessionCache: tls.NewLRUClientSessionCache(16),
	}
}

// verifyCert accepts a certificate that verifies against the roots, one the
// user pinned or accepted earlier, or one the user confirms now.
func (f *FTP) verifyCert(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("the server sent no certificate")
	}
	leaf := cs.PeerCertificates[0]
	inter := x509.NewCertPool()
	for _, c := range cs.PeerCertificates[1:] {
		inter.AddCert(c)
	}
	_, verr := leaf.Verify(x509.VerifyOptions{
		DNSName:       f.cfg.Host,
		Roots:         f.cfg.RootCAs,
		Intermediates: inter,
	})
	if verr == nil {
		return nil
	}
	fp := CertFingerprint(leaf)
	f.mu.Lock()
	trusted := fp == f.cfg.TrustedCert || fp == f.accepted
	f.mu.Unlock()
	if trusted {
		return nil
	}
	if f.cfg.ConfirmCert == nil || !f.cfg.ConfirmCert(CertInfo{Host: f.cfg.Host, Fingerprint: fp, Reason: verr}) {
		return fmt.Errorf("%w: %v", ErrCertRejected, verr)
	}
	f.mu.Lock()
	f.accepted = fp
	f.mu.Unlock()
	return nil
}

// dial opens and logs in one connection.
func (f *FTP) dial(ctx context.Context) (*ftp.ServerConn, error) {
	timeout := f.cfg.DialTimeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	addr := net.JoinHostPort(f.cfg.Host, strconv.Itoa(f.cfg.Port))
	opts := []ftp.DialOption{ftp.DialWithContext(ctx), ftp.DialWithTimeout(timeout)}
	switch f.cfg.TLS {
	case TLSExplicit:
		opts = append(opts, ftp.DialWithExplicitTLS(f.tlsConfig()))
	case TLSImplicit:
		opts = append(opts, ftp.DialWithTLS(f.tlsConfig()))
	}
	conn, err := ftp.Dial(addr, opts...)
	if err != nil {
		return nil, dialError(ctx, addr, err)
	}
	user, password := f.cfg.User, f.cfg.Password
	if user == "" {
		user, password = "anonymous", "gcom@"
	}
	if err := conn.Login(user, password); err != nil {
		_ = conn.Quit()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("log in to %s: %w", addr, mapFTPError(err))
	}
	return conn, nil
}

// dialError keeps ErrCertRejected recognisable and reports cancellation.
func dialError(ctx context.Context, addr string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, ErrCertRejected) {
		return err
	}
	return fmt.Errorf("connect to %s: %w", addr, err)
}

// get returns a working connection, opening one when none is idle.
func (f *FTP) get() (*ftp.ServerConn, error) {
	f.slots <- struct{}{} // waits while all connections are busy
	for {
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			<-f.slots
			return nil, errors.New("the connection is closed")
		}
		if n := len(f.idle); n > 0 {
			conn := f.idle[n-1]
			f.idle = f.idle[:n-1]
			f.mu.Unlock()
			if conn.NoOp() != nil { // the server dropped it while idle
				_ = conn.Quit()
				continue
			}
			return conn, nil
		}
		f.mu.Unlock()
		break
	}
	conn, err := f.dial(context.Background())
	if err != nil {
		<-f.slots
		return nil, err
	}
	return conn, nil
}

// put returns a healthy connection to the pool; a broken one is dropped.
func (f *FTP) put(conn *ftp.ServerConn, healthy bool) {
	defer func() { <-f.slots }()
	f.mu.Lock()
	if healthy && !f.closed {
		f.idle = append(f.idle, conn)
		f.mu.Unlock()
		return
	}
	f.mu.Unlock()
	go func() { _ = conn.Quit() }()
}

// Close ends all connections.
func (f *FTP) Close() error {
	f.mu.Lock()
	f.closed = true
	idle := f.idle
	f.idle = nil
	f.mu.Unlock()
	var first error
	for _, c := range idle {
		if err := c.Quit(); err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return fmt.Errorf("close FTP connection: %w", first)
	}
	return nil
}

// IsRemote implements Remote.
func (*FTP) IsRemote() bool { return true }

// Label implements Labeler.
func (f *FTP) Label() string { return f.label }

// ID implements FS.
func (f *FTP) ID() string { return f.id }

// Encrypted reports whether the connection uses TLS.
func (f *FTP) Encrypted() bool { return f.cfg.TLS != TLSNone }

// mapFTPError turns the server's "not found" into fs.ErrNotExist.
func mapFTPError(err error) error {
	var te *textproto.Error
	if errors.As(err, &te) && te.Code == ftp.StatusFileUnavailable {
		return fmt.Errorf("%w (%v)", fs.ErrNotExist, err)
	}
	return err
}

// List implements FS.
func (f *FTP) List(dir string) ([]Entry, error) {
	conn, err := f.get()
	if err != nil {
		return nil, err
	}
	raw, err := conn.List(dir)
	if err != nil {
		f.put(conn, !isConnError(err))
		return nil, fmt.Errorf("read directory %q: %w", dir, mapFTPError(err))
	}
	entries := make([]Entry, 0, len(raw))
	for _, e := range raw {
		if e.Name == "." || e.Name == ".." {
			continue
		}
		entry := entryFromFTP(e)
		if entry.IsSymlink {
			// A link to a directory must be enterable like a directory.
			if conn.ChangeDir(path.Join(dir, e.Name)) == nil {
				entry.IsDir = true
			}
		}
		entries = append(entries, entry)
	}
	f.put(conn, true)
	return entries, nil
}

// isConnError reports whether err means the connection itself is unusable,
// as opposed to the server refusing one command with a reply code.
func isConnError(err error) bool {
	var te *textproto.Error
	return !errors.As(err, &te)
}

func entryFromFTP(e *ftp.Entry) Entry {
	entry := Entry{Name: e.Name, Size: int64(e.Size), ModTime: e.Time, Mode: 0o644}
	switch e.Type {
	case ftp.EntryTypeFolder:
		entry.IsDir, entry.Mode = true, fs.ModeDir|0o755
	case ftp.EntryTypeLink:
		entry.IsSymlink, entry.Mode = true, fs.ModeSymlink|0o777
	}
	return entry
}

// Stat implements FS. FTP has no portable single-file query, so the parent
// directory is listed.
func (f *FTP) Stat(p string) (Entry, error) {
	p = path.Clean(p)
	if p == "/" {
		return Entry{Name: "/", IsDir: true, Mode: fs.ModeDir | 0o755}, nil
	}
	entries, err := f.List(path.Dir(p))
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", p, err)
	}
	name := path.Base(p)
	for _, e := range entries {
		if e.Name == name {
			return e, nil
		}
	}
	return Entry{}, fmt.Errorf("stat %q: %w", p, fs.ErrNotExist)
}

// ftpReader returns the connection to the pool when the file is read to the
// end, and drops it when the download is abandoned half way.
type ftpReader struct {
	f    *FTP
	conn *ftp.ServerConn
	resp *ftp.Response
	eof  bool
	err  error
	once sync.Once
}

func (r *ftpReader) Read(b []byte) (int, error) {
	n, err := r.resp.Read(b)
	if errors.Is(err, io.EOF) {
		r.eof = true
	}
	return n, err
}

func (r *ftpReader) Close() error {
	r.once.Do(func() {
		cerr := r.resp.Close()
		r.f.put(r.conn, r.eof && cerr == nil)
		// An abandoned download ends with an error reply; that is no failure.
		if r.eof && cerr != nil {
			r.err = fmt.Errorf("finish download: %w", cerr)
		}
	})
	return r.err
}

// Open implements FS.
func (f *FTP) Open(p string) (io.ReadCloser, error) {
	conn, err := f.get()
	if err != nil {
		return nil, err
	}
	resp, err := conn.Retr(p)
	if err != nil {
		f.put(conn, !isConnError(err))
		return nil, fmt.Errorf("open %q: %w", p, mapFTPError(err))
	}
	return &ftpReader{f: f, conn: conn, resp: resp}, nil
}

// ftpWriter feeds an upload that runs in the background through a pipe.
type ftpWriter struct {
	pw   *io.PipeWriter
	done chan error
	once sync.Once
	err  error
	path string
}

func (w *ftpWriter) Write(b []byte) (int, error) {
	n, err := w.pw.Write(b)
	if err != nil {
		return n, fmt.Errorf("upload %q: %w", w.path, err)
	}
	return n, nil
}

func (w *ftpWriter) Close() error {
	w.once.Do(func() {
		_ = w.pw.Close()
		if err := <-w.done; err != nil {
			w.err = fmt.Errorf("upload %q: %w", w.path, mapFTPError(err))
		}
	})
	return w.err
}

// Create implements FS. FTP cannot set permissions at creation, so perm is
// ignored.
func (f *FTP) Create(p string, _ fs.FileMode) (io.WriteCloser, error) {
	conn, err := f.get()
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := conn.Stor(p, pr)
		// Unblocks the writer when the server stopped listening early.
		if err != nil {
			_ = pr.CloseWithError(err)
		} else {
			_ = pr.Close()
		}
		f.put(conn, err == nil || !isConnError(err))
		done <- err
	}()
	return &ftpWriter{pw: pw, done: done, path: p}, nil
}

// Mkdir implements FS.
func (f *FTP) Mkdir(p string, _ fs.FileMode) error {
	return f.simple("create directory", p, func(c *ftp.ServerConn) error { return c.MakeDir(p) })
}

// Remove implements FS.
func (f *FTP) Remove(p string) error {
	e, err := f.Stat(p)
	if err != nil {
		return fmt.Errorf("remove %q: %w", p, err)
	}
	if e.IsDir && !e.IsSymlink {
		return f.simple("remove directory", p, func(c *ftp.ServerConn) error { return c.RemoveDir(p) })
	}
	return f.simple("remove", p, func(c *ftp.ServerConn) error { return c.Delete(p) })
}

// Rename implements FS.
func (f *FTP) Rename(oldPath, newPath string) error {
	return f.simple("rename", oldPath+" to "+newPath, func(c *ftp.ServerConn) error { return c.Rename(oldPath, newPath) })
}

// simple runs one command on a pooled connection.
func (f *FTP) simple(what, subject string, run func(*ftp.ServerConn) error) error {
	conn, err := f.get()
	if err != nil {
		return err
	}
	err = run(conn)
	f.put(conn, err == nil || !isConnError(err))
	if err != nil {
		return fmt.Errorf("%s %q: %w", what, subject, mapFTPError(err))
	}
	return nil
}

// Join implements FS.
func (*FTP) Join(elem ...string) string { return path.Join(elem...) }

// Parent implements FS.
func (*FTP) Parent(p string) string { return path.Dir(p) }

// IsAbs implements FS.
func (*FTP) IsAbs(p string) bool { return path.IsAbs(p) }

// Home implements FS: the directory the server put the user in after login.
func (f *FTP) Home() (string, error) { return f.home, nil }
