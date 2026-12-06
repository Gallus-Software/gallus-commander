package custom

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMissingFilesAreEmpty(t *testing.T) {
	dir := t.TempDir()
	if c, err := LoadTheme(filepath.Join(dir, "theme.toml")); err != nil || len(c) != 0 {
		t.Errorf("theme = %v, %v", c, err)
	}
	if m, err := LoadMenu(filepath.Join(dir, "menu.toml")); err != nil || len(m) != 0 {
		t.Errorf("menu = %v, %v", m, err)
	}
	if f, err := LoadFileTypes(filepath.Join(dir, "filetypes.toml")); err != nil || len(f) != 0 {
		t.Errorf("filetypes = %v, %v", f, err)
	}
}

func TestLoadAll(t *testing.T) {
	theme := write(t, "theme.toml", "panel_bg = \"black\"\ndir_fg = \"#ffcc00\"\n")
	if c, err := LoadTheme(theme); err != nil || c["panel_bg"] != "black" || c["dir_fg"] != "#ffcc00" {
		t.Errorf("theme = %v, %v", c, err)
	}
	menu := write(t, "menu.toml", `
[[entry]]
key = "t"
title = "Pack"
command = "tar czf %b.tgz %f"

[[entry]]
title = "No command"
`)
	m, err := LoadMenu(menu)
	if err != nil || len(m) != 1 || m[0].Key != "t" || m[0].Command != "tar czf %b.tgz %f" {
		t.Errorf("menu = %+v, %v", m, err)
	}
	types := write(t, "filetypes.toml", `
[[type]]
match = "*.pdf;*.PS"
open = "xdg-open %f"

[[type]]
match = "*"
view = "less %f"
`)
	ft, err := LoadFileTypes(types)
	if err != nil || len(ft) != 2 {
		t.Fatalf("types = %+v, %v", ft, err)
	}
	if got, ok := FindType(ft, "Report.PDF"); !ok || got.Open != "xdg-open %f" {
		t.Errorf("FindType = %+v, %v", got, ok)
	}
	if got, ok := FindType(ft, "notes.txt"); !ok || got.View != "less %f" {
		t.Errorf("fallback type = %+v, %v", got, ok)
	}
}

func TestDamagedFileIsAnError(t *testing.T) {
	bad := write(t, "menu.toml", "[[entry\n")
	if _, err := LoadMenu(bad); err == nil {
		t.Error("a damaged file was accepted")
	}
}

func TestCreateIfMissing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "menu.toml")
	if made, err := CreateIfMissing(p, "# sample\n"); err != nil || !made {
		t.Fatalf("first = %v, %v", made, err)
	}
	if err := os.WriteFile(p, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if made, err := CreateIfMissing(p, "# sample\n"); err != nil || made {
		t.Errorf("second = %v, %v", made, err)
	}
	if data, _ := os.ReadFile(p); string(data) != "mine" {
		t.Errorf("an existing file was overwritten: %q", data)
	}
}
