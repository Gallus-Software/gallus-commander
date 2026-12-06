package hotlist

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAddListRenameRemovePersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "hotlist.toml")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.Add(Entry{Path: "/var/log"})
	if err != nil || a.ID == "" || a.Name != "/var/log" {
		t.Fatalf("Add = %+v, %v", a, err)
	}
	b, err := s.Add(Entry{Name: "  Web  ", Connection: "c1", Path: "/srv/www"})
	if err != nil || b.Name != "Web" {
		t.Fatalf("Add = %+v, %v", b, err)
	}
	// The same place twice gives the existing entry.
	again, err := s.Add(Entry{Name: "other", Path: "/var/log"})
	if err != nil || again.ID != a.ID || len(s.List()) != 2 {
		t.Errorf("duplicate: %+v, %v, %d entries", again, err, len(s.List()))
	}
	// The same path on another connection is a different place.
	if _, err := s.Add(Entry{Connection: "c2", Path: "/var/log"}); err != nil || len(s.List()) != 3 {
		t.Errorf("same path, other connection: %v, %d entries", err, len(s.List()))
	}
	if err := s.Rename(a.ID, "Logs"); err != nil {
		t.Fatal(err)
	}
	if err := s.Remove(b.ID); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	list := loaded.List()
	if len(list) != 2 || list[0].Name != "Logs" || list[0].Path != "/var/log" || list[1].Connection != "c2" {
		t.Errorf("after reload: %+v", list)
	}
	if err := loaded.Remove("nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Remove(unknown) err = %v", err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("file mode = %v, %v; want 0600", info.Mode().Perm(), err)
		}
	}
}

func TestDamagedFileIsAnErrorAndStaysUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hotlist.toml")
	if err := os.WriteFile(path, []byte("this is [not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("a damaged file must be an error")
	}
	if b, _ := os.ReadFile(path); string(b) != "this is [not toml" {
		t.Error("the damaged file was changed")
	}
}

func TestMemoryStoreAndValidation(t *testing.T) {
	s, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Entry{}); err == nil {
		t.Error("an entry without a path must be refused")
	}
	e, err := s.Add(Entry{Path: "/x"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Rename(e.ID, "  "); err == nil {
		t.Error("an empty name must be refused")
	}
}
