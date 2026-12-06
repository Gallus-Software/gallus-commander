package secrets

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/zalando/go-keyring"
)

// fastParams keeps the key derivation quick in tests.
var fastParams = kdfParams{Time: 1, Memory: 64, Threads: 1}

func newTestFile(t *testing.T, path, password string) (*File, *int) {
	t.Helper()
	asked := new(int)
	f := NewFile(path, func(create bool) (string, error) {
		*asked++
		return password, nil
	})
	f.params = fastParams
	return f, asked
}

func TestFileRoundTripAcrossInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.enc")
	f, _ := newTestFile(t, path, "master")
	if err := f.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := f.Set("b", "beta"); err != nil {
		t.Fatal(err)
	}
	g, _ := newTestFile(t, path, "master")
	for k, want := range map[string]string{"a": "alpha", "b": "beta"} {
		if got, err := g.Get(k); err != nil || got != want {
			t.Errorf("Get(%q) = %q, %v; want %q", k, got, err, want)
		}
	}
	if _, err := g.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing key: err = %v, want ErrNotFound", err)
	}
}

func TestFileIsEncryptedAndPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.enc")
	f, _ := newTestFile(t, path, "master")
	if err := f.Set("conn:1", "hunter2-very-secret"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"hunter2-very-secret", "conn:1"} {
		if bytes.Contains(raw, []byte(leak)) {
			t.Errorf("the file contains %q in clear text", leak)
		}
	}
	if info, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Errorf("permissions = %v, want 0600", info.Mode().Perm())
	}
}

func TestFileWrongPasswordIsRefusedAndAskedAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.enc")
	f, _ := newTestFile(t, path, "right")
	if err := f.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	bad, asked := newTestFile(t, path, "wrong")
	if _, err := bad.Get("a"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("err = %v, want ErrWrongPassword", err)
	}
	if _, err := bad.Get("a"); !errors.Is(err, ErrWrongPassword) || *asked != 2 {
		t.Errorf("a failed unlock must ask again: err = %v, asked %d times", err, *asked)
	}
}

func TestFileTamperingIsDetected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.enc")
	f, _ := newTestFile(t, path, "m")
	if err := f.Set("a", "alpha"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	raw[len(raw)-1] ^= 0xff
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	g, _ := newTestFile(t, path, "m")
	if _, err := g.Get("a"); err == nil {
		t.Error("a modified file must not be accepted")
	}
}

func TestFileDoesNotAskForPasswordWhenNothingIsStored(t *testing.T) {
	f, asked := newTestFile(t, filepath.Join(t.TempDir(), "none.enc"), "m")
	if _, err := f.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if err := f.Delete("a"); err != nil {
		t.Errorf("delete of a missing secret: %v", err)
	}
	if *asked != 0 {
		t.Errorf("asked for a password %d times, want 0", *asked)
	}
}

func TestFileDeleteAndOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets.enc")
	f, _ := newTestFile(t, path, "m")
	_ = f.Set("a", "one")
	_ = f.Set("a", "two")
	if got, _ := f.Get("a"); got != "two" {
		t.Errorf("got %q, want the overwritten value", got)
	}
	if err := f.Delete("a"); err != nil {
		t.Fatal(err)
	}
	g, _ := newTestFile(t, path, "m")
	if _, err := g.Get("a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound after delete", err)
	}
}

func TestFileCancelledPassword(t *testing.T) {
	f := NewFile(filepath.Join(t.TempDir(), "s.enc"), func(bool) (string, error) { return "", ErrCancelled })
	if err := f.Set("a", "b"); !errors.Is(err, ErrCancelled) {
		t.Errorf("err = %v, want ErrCancelled", err)
	}
}

func TestKeyringRoundTripAndAvailability(t *testing.T) {
	keyring.MockInit()
	k := NewKeyring()
	if !k.Available() {
		t.Fatal("the mock keyring must count as available")
	}
	if _, err := k.Get("x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if err := k.Set("x", "secret"); err != nil {
		t.Fatal(err)
	}
	if got, err := k.Get("x"); err != nil || got != "secret" {
		t.Errorf("Get = %q, %v", got, err)
	}
	if err := k.Delete("x"); err != nil {
		t.Fatal(err)
	}
	if err := k.Delete("x"); err != nil {
		t.Errorf("deleting twice: %v", err)
	}
}

func TestOpenFallsBackToFileWithoutKeyring(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	s := Open(filepath.Join(t.TempDir(), "s.enc"), nil)
	if s.Kind() != "file" {
		t.Errorf("Kind = %q, want file", s.Kind())
	}
	keyring.MockInit()
	if s := Open("", nil); s.Kind() != "keyring" {
		t.Errorf("Kind = %q, want keyring", s.Kind())
	}
}
