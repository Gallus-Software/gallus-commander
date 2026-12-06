package vfs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestPanelizedListsFilesFromSeveralDirectories(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"a/x.txt", "b/x.txt", "b/y.txt"} {
		p := filepath.Join(root, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(f), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	local := NewLocal()
	var items []PanelItem
	for _, f := range []string{"a/x.txt", "b/x.txt", "b/y.txt"} {
		dir := filepath.Join(root, filepath.FromSlash(filepath.Dir(f)))
		e, err := local.Stat(filepath.Join(dir, filepath.Base(f)))
		if err != nil {
			t.Fatal(err)
		}
		items = append(items, PanelItem{Dir: dir, Entry: e})
	}
	p := NewPanelized(local, "find", items)

	list, err := p.List("/")
	if err != nil || len(list) != 3 {
		t.Fatalf("List = %v, %v", list, err)
	}
	// The second x.txt got a number so that both can be told apart.
	names := []string{list[0].Name, list[1].Name, list[2].Name}
	if names[0] != "x.txt" || names[1] != "x.txt (2)" || names[2] != "y.txt" {
		t.Fatalf("names = %v", names)
	}
	// Join gives the real path, so Open and Remove act on the right file.
	in, err := p.Open(p.Join("/", "x.txt (2)"))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(in)
	in.Close()
	if string(data) != "b/x.txt" {
		t.Errorf("read %q", data)
	}
	if err := p.Remove(p.Join("/", "y.txt")); err != nil {
		t.Fatal(err)
	}
	if list, _ := p.List("/"); len(list) != 2 {
		t.Errorf("a removed file stays in the list: %v", list)
	}
	if _, err := os.Stat(filepath.Join(root, "b", "y.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the file was not removed: %v", err)
	}
	// Nothing can be created in the list itself.
	if _, err := p.Create(p.Join("/", "new.txt"), 0o644); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Create in the list = %v", err)
	}
	if err := p.Mkdir(p.Join("/", "dir"), 0o755); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("Mkdir in the list = %v", err)
	}
	// Going up from a real directory ends in the list at the top of the tree.
	if got := p.Parent("/"); got != "/" {
		t.Errorf("Parent of the root = %q", got)
	}
}
