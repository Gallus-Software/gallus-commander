package vfs

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

// TestSFTPRealServer runs against a real SSH server. It is skipped unless
// these environment variables are set:
//
//	GALLUS_TEST_SFTP_HOST, GALLUS_TEST_SFTP_PORT, GALLUS_TEST_SFTP_USER,
//	GALLUS_TEST_SFTP_KEY (private key file), GALLUS_TEST_SFTP_DIR (a
//	directory the test may create files in).
func TestSFTPRealServer(t *testing.T) {
	host := os.Getenv("GALLUS_TEST_SFTP_HOST")
	if host == "" {
		t.Skip("GALLUS_TEST_SFTP_HOST is not set")
	}
	port, _ := strconv.Atoi(os.Getenv("GALLUS_TEST_SFTP_PORT"))
	workDir := os.Getenv("GALLUS_TEST_SFTP_DIR")
	if workDir == "" {
		t.Fatal("GALLUS_TEST_SFTP_DIR is not set")
	}

	s, err := DialSFTP(context.Background(), SFTPConfig{
		Host: host, Port: port, User: os.Getenv("GALLUS_TEST_SFTP_USER"),
		KeyFile:    os.Getenv("GALLUS_TEST_SFTP_KEY"),
		KnownHosts: filepath.Join(t.TempDir(), "known_hosts"),
		Confirm:    func(HostKeyInfo) bool { return true },
	})
	if err != nil {
		t.Fatalf("DialSFTP: %v", err)
	}
	defer s.Close()

	dir := s.Join(workDir, "real-"+strconv.Itoa(os.Getpid()))
	if err := MkdirAll(s, dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := Delete(context.Background(), s, []string{dir}, Options{}); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	}()

	local := t.TempDir()
	write(t, filepath.Join(local, "tree", "a.txt"), "alpha")
	write(t, filepath.Join(local, "tree", "sub", "b.txt"), "beta")
	// Windows has no executable bit, so the permission check is skipped there.
	if err := os.Chmod(filepath.Join(local, "tree", "a.txt"), 0o750); err != nil {
		t.Fatal(err)
	}

	if _, err := Copy(context.Background(), NewLocal(), s,
		[]Item{{Src: filepath.Join(local, "tree"), Dst: s.Join(dir, "tree")}}, Options{}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	entries, err := s.List(s.Join(dir, "tree"))
	if err != nil || len(entries) != 2 {
		t.Fatalf("List = %+v, %v", entries, err)
	}
	e, err := s.Stat(s.Join(dir, "tree", "a.txt"))
	if err != nil || e.Size != 5 {
		t.Fatalf("Stat = %+v, %v", e, err)
	}
	if runtime.GOOS != "windows" && e.Mode.Perm()&0o100 == 0 {
		t.Errorf("the executable bit was lost: %o", e.Mode.Perm())
	}

	// Rename over an existing file (needs posix-rename on OpenSSH).
	if err := s.Rename(s.Join(dir, "tree", "a.txt"), s.Join(dir, "tree", "sub", "b.txt")); err != nil {
		t.Fatalf("rename over an existing file: %v", err)
	}
	r, err := s.Open(s.Join(dir, "tree", "sub", "b.txt"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	_ = r.Close()
	if string(data) != "alpha" {
		t.Errorf("content after rename = %q, want alpha", data)
	}

	back := t.TempDir()
	if _, err := Copy(context.Background(), s, NewLocal(),
		[]Item{{Src: s.Join(dir, "tree"), Dst: filepath.Join(back, "tree")}}, Options{}); err != nil {
		t.Fatalf("download: %v", err)
	}
	if got := read(t, filepath.Join(back, "tree", "sub", "b.txt")); got != "alpha" {
		t.Errorf("downloaded = %q", got)
	}
}
