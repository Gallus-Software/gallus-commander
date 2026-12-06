package vfs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/net/webdav"
)

// davServer starts an in-memory WebDAV server below /dav/ that wants the
// login anna/secret, and returns its address.
func davServer(t *testing.T) (host string, port int) {
	t.Helper()
	h := &webdav.Handler{Prefix: "/dav", FileSystem: webdav.NewMemFS(), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "anna" || p != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "login", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h2, p2, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	var n int
	for _, c := range p2 {
		n = n*10 + int(c-'0')
	}
	return h2, n
}

func TestWebDAV(t *testing.T) {
	host, port := davServer(t)
	ctx := context.Background()

	if _, err := DialWebDAV(ctx, WebDAVConfig{Host: host, Port: port, User: "anna", Password: "wrong", BasePath: "/dav"}); err == nil {
		t.Fatal("a wrong password must be refused")
	} else if strings.Contains(err.Error(), "wrong") {
		t.Errorf("the password is in the error: %v", err)
	}

	d, err := DialWebDAV(ctx, WebDAVConfig{Host: host, Port: port, User: "anna", Password: "secret", BasePath: "/dav"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if !d.IsRemote() || !strings.HasPrefix(d.Label(), "anna@") {
		t.Errorf("remote = %v, label = %q", d.IsRemote(), d.Label())
	}

	if err := d.Mkdir("/docs", 0o755); err != nil {
		t.Fatal(err)
	}
	w, err := d.Create("/docs/a b.txt", 0o644) // a space in the name
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello dav")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	list, err := d.List("/docs")
	if err != nil || len(list) != 1 || list[0].Name != "a b.txt" || list[0].Size != 9 || list[0].IsDir {
		t.Fatalf("List = %+v, %v", list, err)
	}
	top, err := d.List("/")
	if err != nil || len(top) != 1 || !top[0].IsDir || top[0].Name != "docs" {
		t.Fatalf("List(/) = %+v, %v", top, err)
	}
	r, err := d.Open("/docs/a b.txt")
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "hello dav" {
		t.Errorf("content = %q", got)
	}

	if err := d.Rename("/docs/a b.txt", "/docs/c.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Stat("/docs/a b.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of the old name: %v, want not-exist", err)
	}
	if e, err := d.Stat("/docs/c.txt"); err != nil || e.Size != 9 {
		t.Errorf("Stat = %+v, %v", e, err)
	}

	if err := d.Remove("/docs"); err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Errorf("Remove of a full directory: %v, want a refusal", err)
	}
	if err := d.Remove("/docs/c.txt"); err != nil {
		t.Fatal(err)
	}
	if err := d.Remove("/docs"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Open("/nothing"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Open(missing) = %v, want not-exist", err)
	}
}
