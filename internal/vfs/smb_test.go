package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestSMBRel(t *testing.T) {
	for in, want := range map[string]string{
		"/": "", "": "", ".": "", "/a": "a", "/a/b/": "a/b", "a\\b": "a/b", "/a/../b": "b", "//x": "x",
	} {
		if got := smbRel(in); got != want {
			t.Errorf("smbRel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScrubSMBHidesThePassword(t *testing.T) {
	err := scrubSMB(errors.New("login failed for secret123"), "secret123")
	if strings.Contains(err.Error(), "secret123") {
		t.Errorf("password in %q", err)
	}
	orig := errors.New("plain")
	if scrubSMB(orig, "") != orig {
		t.Error("an error without the password must pass unchanged")
	}
}

func TestDialSMBNeedsAShare(t *testing.T) {
	if _, err := DialSMB(context.Background(), SMBConfig{Host: "127.0.0.1"}); err == nil {
		t.Error("a missing share must be an error")
	}
}

// TestSMBRealServer runs against a real SMB server. Set GALLUS_TEST_SMB_HOST,
// GALLUS_TEST_SMB_SHARE, GALLUS_TEST_SMB_USER and GALLUS_TEST_SMB_PASSWORD
// (optionally GALLUS_TEST_SMB_DOMAIN and GALLUS_TEST_SMB_PORT).
func TestSMBRealServer(t *testing.T) {
	host := os.Getenv("GALLUS_TEST_SMB_HOST")
	if host == "" {
		t.Skip("GALLUS_TEST_SMB_HOST is not set")
	}
	cfg := SMBConfig{
		Host: host, Share: os.Getenv("GALLUS_TEST_SMB_SHARE"), User: os.Getenv("GALLUS_TEST_SMB_USER"),
		Password: os.Getenv("GALLUS_TEST_SMB_PASSWORD"), Domain: os.Getenv("GALLUS_TEST_SMB_DOMAIN"),
	}
	s, err := DialSMB(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	dir := s.Join("/", fmt.Sprintf("gcom-test-%d", os.Getpid()))
	if err := s.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer s.Remove(dir)
	file := s.Join(dir, "a.txt")
	w, err := s.Create(file, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	list, err := s.List(dir)
	if err != nil || len(list) != 1 || list[0].Name != "a.txt" || list[0].Size != 5 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	r, err := s.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "hello" {
		t.Errorf("content = %q", got)
	}
	moved := s.Join(dir, "b.txt")
	if err := s.Rename(file, moved); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Stat of the old name: %v, want not-exist", err)
	}
	if err := s.Remove(moved); err != nil {
		t.Fatal(err)
	}
}
