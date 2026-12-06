// Package config loads and saves the user settings.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Valid values of the settings that take a fixed set of choices.
const (
	LangAuto = "auto"
	LangDE   = "de"
	LangEN   = "en"
	LangFR   = "fr"
	LangIT   = "it"
)

// Themes lists the colour themes; the first is the default.
var Themes = []string{"classic", "dark", "light", "mono"}

// Languages and SortKeys list the valid choices in display order.
var (
	Languages = []string{LangAuto, LangDE, LangEN, LangFR, LangIT}
	SortKeys  = []string{"name", "ext", "size", "time"}
)

// Settings holds all user preferences.
type Settings struct {
	// Language is "auto" (taken from LANG), "de", "en", "fr" or "it".
	Language string `toml:"language"`
	// Mouse enables mouse support.
	Mouse bool `toml:"mouse"`
	// SortKey is the default sort order of the panels: name, ext, size or time.
	SortKey string `toml:"sort_key"`
	// SortReverse reverses the default sort order.
	SortReverse bool `toml:"sort_reverse"`
	// Editor is the external editor used by F4. Empty means the internal
	// editor, "auto" means $EDITOR, then joe, nano and vi; anything else is
	// a command with optional arguments. Ctrl+E always opens the internal
	// editor.
	Editor string `toml:"editor"`
	// ArchiveWarnMB is the size in megabytes from which opening a tar or
	// tar.gz archive asks first; 0 never asks.
	ArchiveWarnMB int `toml:"archive_warn_mb"`
	// Theme is the name of the colour theme: classic, dark, light or mono.
	// Single colours can be changed in theme.toml.
	Theme string `toml:"theme"`
}

// Default returns the settings used when no file exists.
func Default() Settings {
	return Settings{Language: LangAuto, Mouse: true, SortKey: "name", ArchiveWarnMB: 100, Theme: Themes[0]}
}

// normalize replaces invalid values by the defaults.
func (s *Settings) normalize() {
	def := Default()
	s.Editor = strings.TrimSpace(s.Editor)
	if !contains(Languages, s.Language) {
		s.Language = def.Language
	}
	if !contains(SortKeys, s.SortKey) {
		s.SortKey = def.SortKey
	}
	if !contains(Themes, s.Theme) {
		s.Theme = def.Theme
	}
	if s.ArchiveWarnMB < 0 {
		s.ArchiveWarnMB = def.ArchiveWarnMB
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Dir returns the configuration directory, normally ~/.config/gallus-commander.
func Dir() (string, error) {
	parent, err := parentDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, DirName), nil
}

// DirName is the name of the configuration directory.
const DirName = "gallus-commander"

// legacyDirName is the directory of the program's former name.
const legacyDirName = "guisan"

// parentDir is the directory that holds the configuration directory.
func parentDir() (string, error) {
	if runtime.GOOS == "windows" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("determine config directory: %w", err)
		}
		return base, nil
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return x, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("determine home directory: %w", err)
	}
	return filepath.Join(home, ".config"), nil
}

// MigrateLegacyDir moves the configuration of the former name (guisan) to the
// current directory. It does nothing when the new directory exists already or
// the old one does not exist, so it is safe to call at every start. It
// reports whether it moved anything.
func MigrateLegacyDir() (bool, error) {
	parent, err := parentDir()
	if err != nil {
		return false, err
	}
	oldDir, newDir := filepath.Join(parent, legacyDirName), filepath.Join(parent, DirName)
	if _, err := os.Stat(newDir); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, fmt.Errorf("check config directory %q: %w", newDir, err)
	}
	if _, err := os.Stat(oldDir); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("check old config directory %q: %w", oldDir, err)
	}
	if err := os.Rename(oldDir, newDir); err != nil {
		return false, fmt.Errorf("move config directory %q to %q: %w", oldDir, newDir, err)
	}
	return true, nil
}

// Path returns the location of the settings file.
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "settings.toml"), nil
}

// Load reads the settings. A missing file yields the defaults. A damaged file
// also yields the defaults, together with an error describing the damage.
func Load(path string) (Settings, error) {
	s := Default()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return s, nil
		}
		return Default(), fmt.Errorf("read settings %q: %w", path, err)
	}
	if err := toml.Unmarshal(data, &s); err != nil {
		return Default(), fmt.Errorf("parse settings %q: %w", path, err)
	}
	s.normalize()
	return s, nil
}

// Save writes the settings atomically with the permissions 0600.
func Save(path string, s Settings) error {
	s.normalize()
	data, err := toml.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("write settings: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close settings: %w", err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("set permissions of settings: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("replace settings %q: %w", path, err)
	}
	return nil
}
