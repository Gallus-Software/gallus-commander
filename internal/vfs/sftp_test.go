package vfs

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"guisan/internal/sftptest"
)

const (
	testUser     = sftptest.User
	testPassword = sftptest.Password
)

// testServer wraps the shared in-process server for the tests of this package.
type testServer struct {
	host    string
	port    int
	hostKey ssh.Signer
}

func startSFTPServer(t *testing.T) *testServer {
	t.Helper()
	s := sftptest.Start(t)
	return &testServer{host: s.Host, port: s.Port, hostKey: s.HostKey}
}

func (s *testServer) config(t *testing.T, knownHosts string, confirm Confirm) SFTPConfig {
	return SFTPConfig{
		Host: s.host, Port: s.port, User: testUser, Password: testPassword,
		KnownHosts: knownHosts, Confirm: confirm,
	}
}

func trust(HostKeyInfo) bool { return true }

func requirePosix(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the in-process SFTP server serves POSIX paths; run these tests on Linux")
	}
}

func connect(t *testing.T) (*SFTP, string) {
	t.Helper()
	requirePosix(t)
	srv := startSFTPServer(t)
	s, err := DialSFTP(context.Background(), srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), trust))
	if err != nil {
		t.Fatalf("DialSFTP: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, t.TempDir()
}

func TestSFTPBasicOperations(t *testing.T) {
	s, dir := connect(t)

	home, err := s.Home()
	if err != nil || !s.IsAbs(home) {
		t.Fatalf("Home = %q, %v", home, err)
	}
	if !strings.HasPrefix(s.ID(), "sftp:"+testUser+"@") || s.Label() != testUser+"@127.0.0.1" {
		t.Errorf("ID = %q, Label = %q", s.ID(), s.Label())
	}
	if !s.IsRemote() {
		t.Error("SFTP must report itself as remote")
	}

	sub := s.Join(dir, "sub")
	if err := s.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := s.Join(sub, "a.txt")
	w, err := s.Create(file, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello sftp")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	e, err := s.Stat(file)
	if err != nil || e.Size != 10 || e.IsDir || e.Name != "a.txt" {
		t.Fatalf("Stat = %+v, %v", e, err)
	}
	if perm := e.Mode.Perm(); perm != 0o640 {
		t.Errorf("permissions = %o, want 640", perm)
	}

	r, err := s.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(data) != "hello sftp" {
		t.Errorf("read back %q, %v", data, err)
	}

	entries, err := s.List(dir)
	if err != nil || len(entries) != 1 || entries[0].Name != "sub" || !entries[0].IsDir {
		t.Errorf("List = %+v, %v", entries, err)
	}

	renamed := s.Join(sub, "b.txt")
	if err := s.Rename(file, renamed); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(file); err == nil {
		t.Error("old name still exists")
	}

	// Renaming onto an existing file replaces it.
	other := s.Join(sub, "c.txt")
	w, err = s.Create(other, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte("x"))
	_ = w.Close()
	if err := s.Rename(other, renamed); err != nil {
		t.Fatalf("rename over an existing file: %v", err)
	}

	if err := s.Remove(renamed); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(sub); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(sub); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Stat of a removed directory: got %v, want a not-exist error", err)
	}
}

func TestSFTPSymlinkToDirectory(t *testing.T) {
	s, dir := connect(t)
	real := filepath.Join(dir, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	e, err := s.Stat(s.Join(dir, "link"))
	if err != nil {
		t.Fatal(err)
	}
	if !e.IsSymlink || !e.IsDir {
		t.Errorf("IsSymlink=%v IsDir=%v, want true/true", e.IsSymlink, e.IsDir)
	}
}

func TestSFTPParentAndJoin(t *testing.T) {
	s := &SFTP{}
	if got := s.Parent("/a/b"); got != "/a" {
		t.Errorf("Parent(/a/b) = %q", got)
	}
	if got := s.Parent("/"); got != "/" {
		t.Errorf("Parent(/) = %q, want /", got)
	}
	if got := s.Join("/a", "..", "b", "c.txt"); got != "/b/c.txt" {
		t.Errorf("Join = %q", got)
	}
}

func TestCopyFromLocalToSFTPAndBack(t *testing.T) {
	s, remoteDir := connect(t)
	local := NewLocal()
	src := t.TempDir()
	write(t, filepath.Join(src, "tree", "a.txt"), "alpha")
	write(t, filepath.Join(src, "tree", "deep", "b.txt"), "beta")

	var last Progress
	_, err := Copy(context.Background(), local, s,
		[]Item{{Src: filepath.Join(src, "tree"), Dst: s.Join(remoteDir, "tree")}},
		Options{OnProgress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if got := read(t, filepath.Join(remoteDir, "tree", "deep", "b.txt")); got != "beta" {
		t.Errorf("uploaded b.txt = %q", got)
	}
	if last.FilesDone != 2 || last.BytesDone != 9 {
		t.Errorf("progress = %+v", last)
	}

	back := t.TempDir()
	_, err = Copy(context.Background(), s, local,
		[]Item{{Src: s.Join(remoteDir, "tree"), Dst: filepath.Join(back, "tree")}}, Options{})
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if got := read(t, filepath.Join(back, "tree", "a.txt")); got != "alpha" {
		t.Errorf("downloaded a.txt = %q", got)
	}
}

func TestMoveFromLocalToSFTPRemovesSource(t *testing.T) {
	s, remoteDir := connect(t)
	src := t.TempDir()
	write(t, filepath.Join(src, "m", "x.txt"), "x")
	_, err := Move(context.Background(), NewLocal(), s,
		[]Item{{Src: filepath.Join(src, "m"), Dst: s.Join(remoteDir, "m")}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(src, "m")) {
		t.Error("the source directory should be gone after a move")
	}
	if got := read(t, filepath.Join(remoteDir, "m", "x.txt")); got != "x" {
		t.Errorf("x.txt = %q", got)
	}
}

func TestDeleteOnSFTP(t *testing.T) {
	s, dir := connect(t)
	write(t, filepath.Join(dir, "d", "a"), "1")
	write(t, filepath.Join(dir, "d", "sub", "b"), "2")
	if err := Delete(context.Background(), s, []string{s.Join(dir, "d")}, Options{}); err != nil {
		t.Fatal(err)
	}
	if exists(filepath.Join(dir, "d")) {
		t.Error("directory still exists")
	}
}

func TestCopyBetweenTwoSFTPSessions(t *testing.T) {
	requirePosix(t)
	srv := startSFTPServer(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")
	a, err := DialSFTP(context.Background(), srv.config(t, hosts, trust))
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := DialSFTP(context.Background(), srv.config(t, hosts, trust))
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if a.ID() != b.ID() {
		t.Fatalf("two sessions to the same account should share an ID: %q vs %q", a.ID(), b.ID())
	}

	dir := t.TempDir()
	write(t, filepath.Join(dir, "one.txt"), "data")
	if _, err := Move(context.Background(), a, b,
		[]Item{{Src: a.Join(dir, "one.txt"), Dst: b.Join(dir, "two.txt")}}, Options{}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "two.txt")); got != "data" || exists(filepath.Join(dir, "one.txt")) {
		t.Errorf("move between sessions failed")
	}
}

func TestSFTPWrongPassword(t *testing.T) {
	srv := startSFTPServer(t)
	cfg := srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), trust)
	cfg.Password = "hunter2-wrong"
	_, err := DialSFTP(context.Background(), cfg)
	if err == nil {
		t.Fatal("expected a login error")
	}
	if strings.Contains(err.Error(), "hunter2-wrong") || strings.Contains(err.Error(), testPassword) {
		t.Errorf("the error must not contain passwords: %v", err)
	}
}

func TestSFTPCancelledBeforeConnecting(t *testing.T) {
	srv := startSFTPServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := DialSFTP(ctx, srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), trust))
	if err == nil {
		t.Fatal("expected an error for a cancelled context")
	}
}

func TestSFTPCancelDuringHostKeyQuestion(t *testing.T) {
	srv := startSFTPServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	asked := make(chan struct{})
	release := make(chan struct{})
	cfg := srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), func(HostKeyInfo) bool {
		close(asked)
		<-release
		return true
	})
	done := make(chan error, 1)
	go func() {
		_, err := DialSFTP(ctx, cfg)
		done <- err
	}()
	<-asked
	cancel()
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Error("a cancelled connection attempt must fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("DialSFTP did not return after cancelling")
	}
}

func TestDialNeedsHostUserAndCredentials(t *testing.T) {
	if _, err := DialSFTP(context.Background(), SFTPConfig{User: "u", Password: "p"}); err == nil {
		t.Error("missing host should fail")
	}
	if _, err := DialSFTP(context.Background(), SFTPConfig{Host: "h", Password: "p"}); err == nil {
		t.Error("missing user should fail")
	}
	if _, err := DialSFTP(context.Background(), SFTPConfig{Host: "h", User: "u"}); err == nil {
		t.Error("missing credentials should fail")
	}
}

func TestHostKeyUnknownTrustedAndRemembered(t *testing.T) {
	srv := startSFTPServer(t)
	hosts := filepath.Join(t.TempDir(), "sub", "known_hosts")

	var asked int32
	var info HostKeyInfo
	confirm := func(i HostKeyInfo) bool {
		atomic.AddInt32(&asked, 1)
		info = i
		return true
	}
	s, err := DialSFTP(context.Background(), srv.config(t, hosts, confirm))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if asked != 1 {
		t.Fatalf("asked %d times, want 1", asked)
	}
	if info.Fingerprint != ssh.FingerprintSHA256(srv.hostKey.PublicKey()) || !strings.HasPrefix(info.Fingerprint, "SHA256:") {
		t.Errorf("fingerprint = %q", info.Fingerprint)
	}
	if info.Type != "ssh-ed25519" {
		t.Errorf("key type = %q", info.Type)
	}

	data, err := os.ReadFile(hosts)
	if err != nil || !strings.Contains(string(data), "ssh-ed25519") {
		t.Fatalf("known_hosts = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(hosts)
		if st.Mode().Perm() != 0o600 {
			t.Errorf("known_hosts permissions = %o, want 600", st.Mode().Perm())
		}
	}

	// The second connection must not ask again.
	s, err = DialSFTP(context.Background(), srv.config(t, hosts, func(HostKeyInfo) bool {
		t.Error("a known host must not be asked about again")
		return false
	}))
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
}

func TestHostKeyRejectedIsNotRemembered(t *testing.T) {
	srv := startSFTPServer(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")
	_, err := DialSFTP(context.Background(), srv.config(t, hosts, func(HostKeyInfo) bool { return false }))
	if !errors.Is(err, ErrHostKeyRejected) {
		t.Fatalf("got %v, want ErrHostKeyRejected", err)
	}
	if data, _ := os.ReadFile(hosts); len(data) != 0 {
		t.Errorf("a rejected key must not be stored: %q", data)
	}
}

func TestHostKeyWithoutConfirmIsRejected(t *testing.T) {
	srv := startSFTPServer(t)
	_, err := DialSFTP(context.Background(), srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), nil))
	if !errors.Is(err, ErrHostKeyRejected) {
		t.Fatalf("got %v, want ErrHostKeyRejected", err)
	}
}

func TestHostKeyChangedIsRefusedWithoutAsking(t *testing.T) {
	srv := startSFTPServer(t)
	hosts := filepath.Join(t.TempDir(), "known_hosts")

	// Store a different key for this very host and port.
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other, err := ssh.NewSignerFromKey(otherPriv)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureKnownHostsFile(hosts); err != nil {
		t.Fatal(err)
	}
	addr := net.JoinHostPort(srv.host, strconv.Itoa(srv.port))
	if err := appendKnownHost(hosts, addr, other.PublicKey()); err != nil {
		t.Fatal(err)
	}

	_, err = DialSFTP(context.Background(), srv.config(t, hosts, func(HostKeyInfo) bool {
		t.Error("a changed key must never be offered for acceptance")
		return true
	}))
	var changed *HostKeyChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("got %v, want HostKeyChangedError", err)
	}
	if changed.Fingerprint != ssh.FingerprintSHA256(srv.hostKey.PublicKey()) || changed.KnownHosts != hosts {
		t.Errorf("error details = %+v", changed)
	}
}

func TestSFTPServedByCommand(t *testing.T) {
	requirePosix(t)
	srv := startSFTPServer(t)
	cfg := srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), trust)
	cfg.Command = sftptest.ExecCommand
	s, err := DialSFTP(context.Background(), cfg)
	if err != nil {
		t.Fatalf("DialSFTP with command: %v", err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := s.List(dir)
	if err != nil || len(entries) != 1 || entries[0].Name != "x.txt" {
		t.Errorf("List = %v, %v", entries, err)
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestSFTPFailingCommandShowsServerMessage(t *testing.T) {
	requirePosix(t)
	srv := startSFTPServer(t)
	cfg := srv.config(t, filepath.Join(t.TempDir(), "known_hosts"), trust)
	cfg.Command = "sudo -n no-such-command"
	_, err := DialSFTP(context.Background(), cfg)
	if err == nil {
		t.Fatal("DialSFTP succeeded with a failing command")
	}
	if !strings.Contains(err.Error(), "command not found") {
		t.Errorf("error %q does not carry the server's message", err)
	}
	if strings.Contains(err.Error(), testPassword) {
		t.Error("error contains the password")
	}
}

func TestSFTPChmodAndOwnerNames(t *testing.T) {
	s, dir := connect(t)
	p := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Chmod(p, 0o600); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 600", info.Mode().Perm())
	}
	e, err := s.Stat(p)
	if err != nil || !e.HasOwner || e.UID != os.Getuid() {
		t.Errorf("Stat owner = %+v, %v; want uid %d", e, err, os.Getuid())
	}
	// Ids and names come from /etc/passwd of the server (here: this machine).
	if name := s.UserName(0); name != "root" {
		t.Errorf("UserName(0) = %q", name)
	}
	if id, err := s.LookupUser("root"); err != nil || id != 0 {
		t.Errorf("LookupUser(root) = %d, %v", id, err)
	}
	if id, err := s.LookupUser("1234"); err != nil || id != 1234 {
		t.Errorf("a number must be taken as it is: %d, %v", id, err)
	}
	if _, err := s.LookupUser("no-such-user-xyz"); err == nil {
		t.Error("an unknown user must fail")
	}
	if os.Getuid() == 0 {
		if err := s.Chown(p, 1, 1); err != nil {
			t.Fatalf("Chown: %v", err)
		}
		if e, _ := s.Stat(p); e.UID != 1 || e.GID != 1 {
			t.Errorf("owner after Chown = %d:%d", e.UID, e.GID)
		}
	}
}
