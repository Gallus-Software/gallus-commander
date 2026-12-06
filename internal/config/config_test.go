package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLoadMissingFileGivesDefaults(t *testing.T) {
	s, err := Load(filepath.Join(t.TempDir(), "settings.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if s != Default() {
		t.Errorf("got %+v, want defaults", s)
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "settings.toml")
	want := Settings{Language: LangDE, Mouse: false, SortKey: "size", SortReverse: true, Editor: "nano -w", Theme: "dark"}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestSavePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions are not available on Windows")
	}
	dir := filepath.Join(t.TempDir(), "guisan")
	path := filepath.Join(dir, "settings.toml")
	if err := Save(path, Default()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("file permissions = %o, want 600", perm)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Errorf("directory permissions = %o, want 700", perm)
	}
}

func TestSaveLeavesNoTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	if err := Save(filepath.Join(dir, "settings.toml"), Default()); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %d entries, want only settings.toml", len(entries))
	}
}

func TestPartialFileKeepsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.toml")
	if err := os.WriteFile(path, []byte("language = \"de\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Language != LangDE || !s.Mouse || s.SortKey != "name" {
		t.Errorf("got %+v", s)
	}
}

func TestInvalidValuesAreReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.toml")
	if err := os.WriteFile(path, []byte("language = \"es\"\nsort_key = \"colour\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Language != LangAuto || s.SortKey != "name" {
		t.Errorf("got %+v", s)
	}
}

func TestDamagedFileReportsErrorAndGivesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.toml")
	if err := os.WriteFile(path, []byte("this is = = not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err == nil {
		t.Fatal("expected an error")
	}
	if s != Default() {
		t.Errorf("got %+v, want defaults", s)
	}
}

func TestDirUsesXDGConfigHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("XDG_CONFIG_HOME is not used on Windows")
	}
	t.Setenv("XDG_CONFIG_HOME", "/custom/config")
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if dir != filepath.Join("/custom/config", "gallus-commander") {
		t.Errorf("Dir() = %q", dir)
	}
}

func TestMigrateLegacyDirMovesOldConfigOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("XDG_CONFIG_HOME is not used on Windows")
	}
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)

	// Nothing to do without an old directory.
	if moved, err := MigrateLegacyDir(); moved || err != nil {
		t.Fatalf("empty: moved = %v, err = %v", moved, err)
	}

	old := filepath.Join(base, "guisan")
	if err := os.MkdirAll(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "settings.toml"), []byte("language = \"de\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if moved, err := MigrateLegacyDir(); !moved || err != nil {
		t.Fatalf("first call: moved = %v, err = %v", moved, err)
	}
	if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the old directory is still there: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(base, DirName, "settings.toml")); err != nil || !strings.Contains(string(b), "de") {
		t.Errorf("settings not moved: %q, %v", b, err)
	}
	if moved, err := MigrateLegacyDir(); moved || err != nil {
		t.Errorf("second call: moved = %v, err = %v", moved, err)
	}
}

func TestMigrateLegacyDirNeverOverwritesTheNewDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("XDG_CONFIG_HOME is not used on Windows")
	}
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	for _, d := range []string{"guisan", DirName} {
		if err := os.MkdirAll(filepath.Join(base, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if moved, err := MigrateLegacyDir(); moved || err != nil {
		t.Errorf("moved = %v, err = %v; both directories exist, so nothing may move", moved, err)
	}
	if _, err := os.Stat(filepath.Join(base, "guisan")); err != nil {
		t.Errorf("the old directory must stay untouched: %v", err)
	}
}

func TestArchiveWarnDefaultsTo100AndKeepsZeroAndRejectsNegative(t *testing.T) {
	if Default().ArchiveWarnMB != 100 {
		t.Errorf("default = %d, want 100", Default().ArchiveWarnMB)
	}
	dir := t.TempDir()
	// A file from an older version has no such key: the default applies.
	old := filepath.Join(dir, "old.toml")
	if err := os.WriteFile(old, []byte("language = \"de\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, err := Load(old); err != nil || s.ArchiveWarnMB != 100 {
		t.Errorf("old file: %+v, %v", s, err)
	}
	// 0 means never and must survive a save and load.
	path := filepath.Join(dir, "s.toml")
	s := Default()
	s.ArchiveWarnMB = 0
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || got.ArchiveWarnMB != 0 {
		t.Errorf("zero: %+v, %v", got, err)
	}
	if err := os.WriteFile(path, []byte("archive_warn_mb = -5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(path); err != nil || got.ArchiveWarnMB != 100 {
		t.Errorf("negative: %+v, %v", got, err)
	}
}
