// Package custom loads the files with which users adapt the program: the
// colour overrides (theme.toml), the user menu (menu.toml) and the actions
// for file types (filetypes.toml). A missing file is not an error. These files
// are written by hand and the program never changes them, except for
// creating a sample when the user asks to edit a missing file.
package custom

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// MenuEntry is one line of the user menu.
type MenuEntry struct {
	// Key is the hotkey, one character; may be empty.
	Key string `toml:"key"`
	// Title is shown in the menu.
	Title string `toml:"title"`
	// Command runs in a shell in the directory of the active panel. It may
	// use the macros %f %s %d %D %F %b %e and %%.
	Command string `toml:"command"`
}

// FileType gives the actions for the files whose names match.
type FileType struct {
	// Match is a list of name patterns separated by ";" (* and ? work), not
	// sensitive to case.
	Match string `toml:"match"`
	// Open runs when Enter is pressed on the file.
	Open string `toml:"open"`
	// View runs instead of the internal viewer (F3).
	View string `toml:"view"`
}

// Matches reports whether name fits the Match patterns.
func (t FileType) Matches(name string) bool {
	name = strings.ToLower(name)
	for _, p := range strings.Split(t.Match, ";") {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}
		if ok, err := path.Match(p, name); err == nil && ok {
			return true
		}
	}
	return false
}

// FindType returns the first file type that matches name.
func FindType(types []FileType, name string) (FileType, bool) {
	for _, t := range types {
		if t.Matches(name) {
			return t, true
		}
	}
	return FileType{}, false
}

func read(file string, v any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read %q: %w", file, err)
	}
	if err := toml.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parse %q: %w", file, err)
	}
	return nil
}

// LoadTheme reads the colour overrides: keys such as panel_bg with a colour
// name or #rrggbb as value.
func LoadTheme(file string) (map[string]string, error) {
	colors := map[string]string{}
	if err := read(file, &colors); err != nil {
		return nil, err
	}
	return colors, nil
}

// LoadMenu reads the user menu.
func LoadMenu(file string) ([]MenuEntry, error) {
	var doc struct {
		Entry []MenuEntry `toml:"entry"`
	}
	if err := read(file, &doc); err != nil {
		return nil, err
	}
	var out []MenuEntry
	for _, e := range doc.Entry {
		if strings.TrimSpace(e.Title) != "" && strings.TrimSpace(e.Command) != "" {
			out = append(out, e)
		}
	}
	return out, nil
}

// LoadFileTypes reads the file types.
func LoadFileTypes(file string) ([]FileType, error) {
	var doc struct {
		Type []FileType `toml:"type"`
	}
	if err := read(file, &doc); err != nil {
		return nil, err
	}
	return doc.Type, nil
}

// CreateIfMissing writes content to file (permissions 0600) when it does not
// exist yet. It reports whether it created the file.
func CreateIfMissing(file, content string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return false, fmt.Errorf("create directory of %q: %w", file, err)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create %q: %w", file, err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("write %q: %w", file, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close %q: %w", file, err)
	}
	return true, nil
}
