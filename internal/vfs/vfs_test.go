package vfs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func names(entries []Entry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestLocalList(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, err := NewLocal().List(dir)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %v", len(entries), names(entries))
	}
	for _, e := range entries {
		switch e.Name {
		case "sub":
			if !e.IsDir {
				t.Errorf("sub should be a directory")
			}
		case "a.txt":
			if e.IsDir || e.Size != 5 {
				t.Errorf("a.txt: IsDir=%v Size=%d, want false/5", e.IsDir, e.Size)
			}
		default:
			t.Errorf("unexpected entry %q", e.Name)
		}
	}
}

func TestLocalListMissing(t *testing.T) {
	if _, err := NewLocal().List(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("expected an error for a missing directory")
	}
}

func TestLocalSymlinkToDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "real"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	e, err := NewLocal().Stat(filepath.Join(dir, "link"))
	if err != nil {
		t.Fatal(err)
	}
	if !e.IsSymlink || !e.IsDir {
		t.Errorf("IsSymlink=%v IsDir=%v, want true/true", e.IsSymlink, e.IsDir)
	}
}

func TestLocalParent(t *testing.T) {
	l := NewLocal()
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	if got := l.Parent(root); got != root {
		t.Errorf("Parent(root) = %q, want %q", got, root)
	}
}

func TestSortDirectoriesFirst(t *testing.T) {
	entries := []Entry{
		{Name: "b.txt"},
		{Name: "Zdir", IsDir: true},
		{Name: "a.txt"},
		{Name: "adir", IsDir: true},
	}
	Sort(entries, SortName, false)
	want := []string{"adir", "Zdir", "a.txt", "b.txt"}
	if got := names(entries); !equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	Sort(entries, SortName, true)
	want = []string{"Zdir", "adir", "b.txt", "a.txt"}
	if got := names(entries); !equal(got, want) {
		t.Errorf("desc: got %v, want %v", got, want)
	}
}

func TestSortByExtSizeTime(t *testing.T) {
	now := time.Now()
	entries := []Entry{
		{Name: "x.zip", Size: 30, ModTime: now.Add(-1 * time.Hour)},
		{Name: "y.go", Size: 10, ModTime: now.Add(-3 * time.Hour)},
		{Name: "z.c", Size: 20, ModTime: now.Add(-2 * time.Hour)},
	}
	cases := []struct {
		key  SortKey
		want []string
	}{
		{SortExt, []string{"z.c", "y.go", "x.zip"}},
		{SortSize, []string{"y.go", "z.c", "x.zip"}},
		{SortTime, []string{"y.go", "z.c", "x.zip"}},
	}
	for _, c := range cases {
		Sort(entries, c.key, false)
		if got := names(entries); !equal(got, c.want) {
			t.Errorf("key %d: got %v, want %v", c.key, got, c.want)
		}
	}
}
