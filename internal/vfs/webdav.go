package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/studio-b12/gowebdav"
)

// WebDAVConfig describes a WebDAV server (Nextcloud, ownCloud, Apache, ...).
// The password is only used for the requests and never appears in errors.
type WebDAVConfig struct {
	Host string
	Port int  // 0 means 80, or 443 with TLS
	TLS  bool // https instead of http
	User string
	// Password is sent with every request.
	Password string
	// BasePath is the URL path that is the top "/" of the file system, for
	// example /remote.php/dav/files/anna.
	BasePath string
	// Timeout limits connecting and waiting for an answer; 0 means 20 seconds.
	Timeout time.Duration
}

// WebDAV is a WebDAV collection as a file system.
type WebDAV struct {
	client *gowebdav.Client
	label  string
	id     string

	mu     sync.Mutex
	closed bool
}

// DialWebDAV checks that the server answers and the login is accepted.
func DialWebDAV(ctx context.Context, cfg WebDAVConfig) (*WebDAV, error) {
	port := cfg.Port
	scheme := "http"
	if cfg.TLS {
		scheme = "https"
	}
	if port == 0 {
		port = 80
		if cfg.TLS {
			port = 443
		}
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	base := "/" + strings.Trim(cfg.BasePath, "/")
	u := url.URL{Scheme: scheme, Host: net.JoinHostPort(cfg.Host, strconv.Itoa(port)), Path: strings.TrimSuffix(base, "/")}

	client := gowebdav.NewClient(u.String(), cfg.User, cfg.Password)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: timeout}).DialContext
	transport.ResponseHeaderTimeout = timeout
	client.SetTransport(transport)

	result := make(chan error, 1)
	go func() { result <- client.Connect() }()
	select {
	case err := <-result:
		if err != nil {
			return nil, fmt.Errorf("connect to %s: %w", cfg.Host, scrubSMB(mapDAVError(err), cfg.Password))
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &WebDAV{
		client: client,
		label:  cfg.User + "@" + cfg.Host,
		id:     "webdav:" + cfg.User + "@" + u.Host + u.Path,
	}, nil
}

// mapDAVError turns "404" into fs.ErrNotExist and explains the usual login
// failures.
func mapDAVError(err error) error {
	if err == nil {
		return nil
	}
	var se gowebdav.StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case http.StatusNotFound:
			return fmt.Errorf("%w (%v)", fs.ErrNotExist, err)
		case http.StatusUnauthorized:
			return fmt.Errorf("the server did not accept the login (401): %w", err)
		case http.StatusForbidden:
			return fmt.Errorf("the server refused access (403): %w", err)
		}
	}
	return err
}

func (w *WebDAV) usable() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("the WebDAV connection is closed")
	}
	return nil
}

func davPath(p string) string { return path.Clean("/" + strings.ReplaceAll(p, "\\", "/")) }

// IsRemote implements Remote.
func (*WebDAV) IsRemote() bool { return true }

// Label implements Labeler.
func (w *WebDAV) Label() string { return w.label }

// ID implements FS.
func (w *WebDAV) ID() string { return w.id }

// Close implements io.Closer; WebDAV keeps no session open.
func (w *WebDAV) Close() error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	return nil
}

func entryFromDAV(info fs.FileInfo) Entry {
	return Entry{Name: info.Name(), Size: info.Size(), ModTime: info.ModTime(), Mode: info.Mode(), IsDir: info.IsDir()}
}

// List implements FS.
func (w *WebDAV) List(dir string) ([]Entry, error) {
	if err := w.usable(); err != nil {
		return nil, err
	}
	infos, err := w.client.ReadDir(davPath(dir))
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, mapDAVError(err))
	}
	out := make([]Entry, 0, len(infos))
	for _, info := range infos {
		if info.Name() == "" || info.Name() == "." || info.Name() == ".." {
			continue
		}
		out = append(out, entryFromDAV(info))
	}
	return out, nil
}

// Stat implements FS.
func (w *WebDAV) Stat(p string) (Entry, error) {
	if err := w.usable(); err != nil {
		return Entry{}, err
	}
	info, err := w.client.Stat(davPath(p))
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", p, mapDAVError(err))
	}
	e := entryFromDAV(info)
	if davPath(p) == "/" {
		e.Name = "/"
	}
	return e, nil
}

// Open implements FS.
func (w *WebDAV) Open(p string) (io.ReadCloser, error) {
	if err := w.usable(); err != nil {
		return nil, err
	}
	rc, err := w.client.ReadStream(davPath(p))
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, mapDAVError(err))
	}
	return rc, nil
}

// davWriter streams what is written to the server in a background request.
type davWriter struct {
	pw   *io.PipeWriter
	done chan error
	name string
}

func (d *davWriter) Write(b []byte) (int, error) { return d.pw.Write(b) }

func (d *davWriter) Close() error {
	_ = d.pw.Close()
	if err := <-d.done; err != nil {
		return fmt.Errorf("write %q: %w", d.name, mapDAVError(err))
	}
	return nil
}

// Create implements FS. The upload runs while the data is written.
func (w *WebDAV) Create(p string, _ fs.FileMode) (io.WriteCloser, error) {
	if err := w.usable(); err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	target := davPath(p)
	go func() {
		err := w.client.WriteStream(target, pr, 0o644)
		pr.CloseWithError(err)
		done <- err
	}()
	return &davWriter{pw: pw, done: done, name: p}, nil
}

// Mkdir implements FS.
func (w *WebDAV) Mkdir(p string, _ fs.FileMode) error {
	if err := w.usable(); err != nil {
		return err
	}
	if err := w.client.Mkdir(davPath(p), 0o755); err != nil {
		return fmt.Errorf("create directory %q: %w", p, mapDAVError(err))
	}
	return nil
}

// Remove implements FS. A directory must be empty: DELETE on a WebDAV
// collection would remove everything below it.
func (w *WebDAV) Remove(p string) error {
	if err := w.usable(); err != nil {
		return err
	}
	e, err := w.Stat(p)
	if err != nil {
		return fmt.Errorf("remove %q: %w", p, err)
	}
	if e.IsDir {
		list, err := w.List(p)
		if err != nil {
			return err
		}
		if len(list) > 0 {
			return fmt.Errorf("remove %q: directory not empty", p)
		}
	}
	if err := w.client.Remove(davPath(p)); err != nil {
		return fmt.Errorf("remove %q: %w", p, mapDAVError(err))
	}
	return nil
}

// Rename implements FS. An existing target is not replaced.
func (w *WebDAV) Rename(oldPath, newPath string) error {
	if err := w.usable(); err != nil {
		return err
	}
	if err := w.client.Rename(davPath(oldPath), davPath(newPath), false); err != nil {
		return fmt.Errorf("rename %q: %w", oldPath, mapDAVError(err))
	}
	return nil
}

// Join implements FS.
func (*WebDAV) Join(elem ...string) string { return path.Join(elem...) }

// Parent implements FS.
func (*WebDAV) Parent(p string) string { return path.Dir(p) }

// IsAbs implements FS.
func (*WebDAV) IsAbs(p string) bool { return path.IsAbs(p) }

// Home implements FS: the top of the collection.
func (*WebDAV) Home() (string, error) { return "/", nil }
