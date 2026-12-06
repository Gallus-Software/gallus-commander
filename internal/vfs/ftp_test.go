package vfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"guisan/internal/ftptest"
)

func dialTest(t *testing.T, srv *ftptest.Server, mode TLSMode, mod func(*FTPConfig)) (*FTP, error) {
	t.Helper()
	cfg := FTPConfig{
		Host: srv.Host, Port: srv.Port, User: ftptest.User, Password: ftptest.Password,
		TLS: mode, DialTimeout: 5 * time.Second,
	}
	if mod != nil {
		mod(&cfg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	f, err := DialFTP(ctx, cfg)
	if err == nil {
		t.Cleanup(func() { _ = f.Close() })
	}
	return f, err
}

func mustDial(t *testing.T, srv *ftptest.Server, mode TLSMode, mod func(*FTPConfig)) *FTP {
	t.Helper()
	f, err := dialTest(t, srv, mode, mod)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	return f
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFTPFileOperations(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	writeFile(t, srv.Dir, "a.txt", "alpha")
	if err := os.Mkdir(filepath.Join(srv.Dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	f := mustDial(t, srv, TLSNone, nil)

	home, err := f.Home()
	if err != nil || home != "/" {
		t.Fatalf("Home = %q, %v; want /", home, err)
	}
	entries, err := f.List("/")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Entry{}
	for _, e := range entries {
		got[e.Name] = e
	}
	if len(got) != 2 || got["a.txt"].Size != 5 || got["a.txt"].IsDir || !got["sub"].IsDir {
		t.Errorf("listing = %+v", entries)
	}

	// Upload, download, rename, delete.
	w, err := f.Create("/sub/new.txt", 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, "hello ftp"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close upload: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(srv.Dir, "sub", "new.txt")); string(b) != "hello ftp" {
		t.Errorf("uploaded content = %q", b)
	}
	r, err := f.Open("/sub/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	if err != nil || string(data) != "hello ftp" {
		t.Errorf("download = %q, %v", data, err)
	}
	if err := r.Close(); err != nil {
		t.Errorf("close download: %v", err)
	}
	if err := f.Rename("/sub/new.txt", "/sub/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Stat("/sub/new.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("old name: err = %v, want fs.ErrNotExist", err)
	}
	if e, err := f.Stat("/sub/renamed.txt"); err != nil || e.Size != 9 {
		t.Errorf("Stat = %+v, %v", e, err)
	}
	if err := f.Mkdir("/made", 0o755); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(srv.Dir, "made")); err != nil || !st.IsDir() {
		t.Errorf("directory not created: %v", err)
	}
	if err := f.Remove("/sub/renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if err := f.Remove("/made"); err != nil {
		t.Fatalf("remove directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(srv.Dir, "made")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("directory still exists: %v", err)
	}
	if _, err := f.Stat("/"); err != nil {
		t.Errorf("Stat of the root: %v", err)
	}
}

func TestFTPErrorsAreWrappedWithContext(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	f := mustDial(t, srv, TLSNone, nil)
	if _, err := f.List("/missing"); err == nil || !strings.Contains(err.Error(), "/missing") {
		t.Errorf("List error = %v, want the path in it", err)
	}
	if _, err := f.Open("/missing.txt"); err == nil || !strings.Contains(err.Error(), "missing.txt") {
		t.Errorf("Open error = %v", err)
	}
	if err := f.Remove("/missing.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Remove error = %v, want fs.ErrNotExist", err)
	}
}

func TestFTPWrongPassword(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	_, err := dialTest(t, srv, TLSNone, func(c *FTPConfig) { c.Password = "wrong-password-xyz" })
	if err == nil {
		t.Fatal("login with a wrong password must fail")
	}
	if strings.Contains(err.Error(), "wrong-password-xyz") {
		t.Errorf("the error leaks the password: %v", err)
	}
}

func TestFTPConnectionRefused(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	_, err := dialTest(t, srv, TLSNone, func(c *FTPConfig) { c.Port = 1 })
	if err == nil {
		t.Error("want an error for a closed port")
	}
}

func TestFTPListWhileDownloading(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	writeFile(t, srv.Dir, "big.bin", strings.Repeat("x", 1<<20))
	f := mustDial(t, srv, TLSNone, nil)
	r, err := f.Open("/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	// A listing must work although a transfer holds one connection.
	if _, err := f.List("/"); err != nil {
		t.Errorf("list during a download: %v", err)
	}
	n, err := io.Copy(io.Discard, r)
	if err != nil || n != 1<<20 {
		t.Errorf("copied %d bytes, %v", n, err)
	}
	if err := r.Close(); err != nil {
		t.Error(err)
	}
}

func TestFTPAbandonedDownloadKeepsFileSystemUsable(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	writeFile(t, srv.Dir, "big.bin", strings.Repeat("y", 4<<20))
	f := mustDial(t, srv, TLSNone, func(c *FTPConfig) { c.MaxConns = 1 })
	r, err := f.Open("/big.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(r, make([]byte, 100)); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Errorf("closing half way: %v", err)
	}
	// With a single connection allowed, the next call needs a fresh one.
	if _, err := f.List("/"); err != nil {
		t.Errorf("list after an abandoned download: %v", err)
	}
}

func TestFTPLargeUploadRoundTrip(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	f := mustDial(t, srv, TLSNone, nil)
	payload := bytes.Repeat([]byte("0123456789abcdef"), 1<<16) // 1 MiB
	w, err := f.Create("/up.bin", 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(srv.Dir, "up.bin")); !bytes.Equal(b, payload) {
		t.Errorf("uploaded %d bytes, content differs", len(b))
	}
}

func TestFTPCopiesThroughOpsEngine(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	writeFile(t, srv.Dir, "src.txt", "from the server")
	f := mustDial(t, srv, TLSNone, nil)
	local := NewLocal()
	dst := filepath.Join(t.TempDir(), "copy.txt")
	r, err := f.Open("/src.txt")
	if err != nil {
		t.Fatal(err)
	}
	w, err := local.Create(dst, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(w, r); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	_ = r.Close()
	if b, _ := os.ReadFile(dst); string(b) != "from the server" {
		t.Errorf("copy = %q", b)
	}
}

func TestFTPIDsAndLabels(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	f := mustDial(t, srv, TLSNone, nil)
	if !strings.HasPrefix(f.ID(), "ftp:"+ftptest.User+"@") || f.Label() != ftptest.User+"@"+srv.Host {
		t.Errorf("ID = %q, Label = %q", f.ID(), f.Label())
	}
	if !f.IsRemote() || f.Encrypted() {
		t.Error("a plain FTP file system is remote and not encrypted")
	}
}

func TestFTPUseAfterCloseFails(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	f := mustDial(t, srv, TLSNone, nil)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.List("/"); err == nil {
		t.Error("a closed file system must refuse work")
	}
}

func TestFTPCancelDuringDial(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Plain)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := DialFTP(ctx, FTPConfig{Host: srv.Host, Port: srv.Port, User: ftptest.User, Password: ftptest.Password})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

// ---- FTPS ----

func TestFTPSVerifiedCertificateNeedsNoQuestion(t *testing.T) {
	for name, mode := range map[string]struct {
		srv ftptest.Mode
		tls TLSMode
	}{
		"explicit": {ftptest.Explicit, TLSExplicit},
		"implicit": {ftptest.Implicit, TLSImplicit},
	} {
		t.Run(name, func(t *testing.T) {
			srv := ftptest.Start(t, mode.srv)
			writeFile(t, srv.Dir, "s.txt", "secret data")
			var asked atomic.Int32
			f := mustDial(t, srv, mode.tls, func(c *FTPConfig) {
				c.RootCAs = srv.Pool
				c.ConfirmCert = func(CertInfo) bool { asked.Add(1); return true }
			})
			if !f.Encrypted() {
				t.Error("must be encrypted")
			}
			r, err := f.Open("/s.txt")
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(r)
			_ = r.Close()
			if string(b) != "secret data" {
				t.Errorf("content = %q", b)
			}
			if asked.Load() != 0 || f.AcceptedCert() != "" {
				t.Errorf("a verified certificate must not be questioned (asked %d times)", asked.Load())
			}
		})
	}
}

func TestFTPSUnknownCertificateIsRefusedWithoutConfirmation(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	_, err := dialTest(t, srv, TLSExplicit, nil)
	if !errors.Is(err, ErrCertRejected) {
		t.Errorf("err = %v, want ErrCertRejected", err)
	}
}

func TestFTPSUnknownCertificateAskedAndRemembered(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	writeFile(t, srv.Dir, "a.txt", "a")
	var info CertInfo
	var asked atomic.Int32
	f := mustDial(t, srv, TLSExplicit, func(c *FTPConfig) {
		c.ConfirmCert = func(ci CertInfo) bool { info = ci; asked.Add(1); return true }
	})
	want := CertFingerprint(srv.Cert)
	if info.Fingerprint != want || !strings.HasPrefix(want, "SHA256:") || info.Host != srv.Host || info.Reason == nil {
		t.Errorf("CertInfo = %+v, want fingerprint %q", info, want)
	}
	if f.AcceptedCert() != want {
		t.Errorf("AcceptedCert = %q, want %q", f.AcceptedCert(), want)
	}
	// More connections and the data channels use the accepted certificate
	// without asking again.
	if _, err := f.List("/"); err != nil {
		t.Fatal(err)
	}
	r, err := f.Open("/a.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(r)
	_ = r.Close()
	if n := asked.Load(); n != 1 {
		t.Errorf("asked %d times, want once", n)
	}
}

func TestFTPSDeclinedCertificateFails(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	_, err := dialTest(t, srv, TLSExplicit, func(c *FTPConfig) {
		c.ConfirmCert = func(CertInfo) bool { return false }
	})
	if !errors.Is(err, ErrCertRejected) {
		t.Errorf("err = %v, want ErrCertRejected", err)
	}
}

func TestFTPSPinnedFingerprintNeedsNoQuestion(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	var asked atomic.Int32
	mustDial(t, srv, TLSExplicit, func(c *FTPConfig) {
		c.TrustedCert = CertFingerprint(srv.Cert)
		c.ConfirmCert = func(CertInfo) bool { asked.Add(1); return false }
	})
	if asked.Load() != 0 {
		t.Error("a pinned certificate must be accepted without a question")
	}
}

func TestFTPSWrongPinnedFingerprintStillAsks(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	var asked atomic.Int32
	_, err := dialTest(t, srv, TLSExplicit, func(c *FTPConfig) {
		c.TrustedCert = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
		c.ConfirmCert = func(CertInfo) bool { asked.Add(1); return false }
	})
	if !errors.Is(err, ErrCertRejected) || asked.Load() != 1 {
		t.Errorf("err = %v, asked %d times; a changed certificate must be questioned", err, asked.Load())
	}
}

func TestPlainClientCannotTalkToEncryptedOnlyServer(t *testing.T) {
	srv := ftptest.Start(t, ftptest.Explicit)
	if _, err := dialTest(t, srv, TLSNone, nil); err == nil {
		t.Error("a server that requires TLS must not accept plain FTP logins")
	}
}
