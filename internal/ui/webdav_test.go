package ui

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/webdav"

	"guisan/internal/config"
	"guisan/internal/connections"
)

func startDAV(t *testing.T) (host string, port int, dir string) {
	t.Helper()
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "d.txt"), []byte("dav"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &webdav.Handler{Prefix: "/dav", FileSystem: webdav.Dir(dir), LockSystem: webdav.NewMemLS()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "anna" || p != "secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="t"`)
			http.Error(w, "login", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	hostPort := strings.TrimPrefix(srv.URL, "http://")
	host, p, err := net.SplitHostPort(hostPort)
	if err != nil {
		t.Fatal(err)
	}
	port, _ = strconv.Atoi(p)
	return host, port, dir
}

func TestPlainWebDAVWarnsAndThenShowsTheFiles(t *testing.T) {
	host, port, _ := startDAV(t)
	ta := startTestApp(t, config.Default())
	ta.saveConn(connections.Connection{
		Name: "dav", Protocol: connections.WebDAV, Host: host, Port: port, User: "anna",
		StartDir: "/dav", Auth: connections.AuthPassword,
	}, "secret")
	ta.openSaved()
	ta.waitFor("the http warning", func() bool { return ta.hasModal("httpwarning") })
	time.Sleep(100 * time.Millisecond)
	if _, _, ok := findAbove(ta, "Unencrypted connection"); !ok {
		t.Errorf("the warning text is missing:\n%s", dumpScreen(ta.screen))
	}
	ta.clickAbove(" Yes ")
	ta.waitForRemoteFile("d.txt")
}
