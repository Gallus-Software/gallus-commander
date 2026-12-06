// Package hotlist keeps the favourite directories in hotlist.toml: places on
// this computer and places on saved connections.
package hotlist

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
)

// Entry is one favourite place.
type Entry struct {
	ID   string `toml:"id"`
	Name string `toml:"name"`
	// Connection is the id of a saved connection; empty for this computer.
	Connection string `toml:"connection,omitempty"`
	Path       string `toml:"path"`
}

// ErrNotFound is returned for an unknown entry id.
var ErrNotFound = errors.New("hotlist entry not found")

type fileData struct {
	Entry []Entry `toml:"entry"`
}

// Store is the list of favourites, backed by a file. A store with an empty
// path lives in memory only.
type Store struct {
	path string

	mu      sync.Mutex
	entries []Entry
}

// Load reads the file. A missing file is an empty list; a damaged file is an
// error and is left untouched.
func Load(path string) (*Store, error) {
	s := &Store{path: path}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, fmt.Errorf("read hotlist: %w", err)
	}
	var data fileData
	if err := toml.Unmarshal(raw, &data); err != nil {
		return s, fmt.Errorf("parse %s: %w", path, err)
	}
	s.entries = data.Entry
	return s, nil
}

// List returns a copy of the entries in the order the user has them.
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Entry(nil), s.entries...)
}

// Add stores a place. Adding a place that is in the list already returns the
// existing entry without a second one.
func (s *Store) Add(e Entry) (Entry, error) {
	e.Name = strings.TrimSpace(e.Name)
	if e.Path == "" {
		return Entry{}, errors.New("no path given")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.entries {
		if x.Connection == e.Connection && x.Path == e.Path {
			return x, nil
		}
	}
	id, err := newID()
	if err != nil {
		return Entry{}, err
	}
	e.ID = id
	if e.Name == "" {
		e.Name = e.Path
	}
	old := s.entries
	s.entries = append(append([]Entry(nil), s.entries...), e)
	if err := s.saveLocked(); err != nil {
		s.entries = old
		return Entry{}, err
	}
	return e, nil
}

// Rename changes the name of an entry.
func (s *Store) Rename(id, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("no name given")
	}
	return s.change(id, func(list []Entry, i int) []Entry {
		list[i].Name = name
		return list
	})
}

// Remove deletes an entry.
func (s *Store) Remove(id string) error {
	return s.change(id, func(list []Entry, i int) []Entry {
		return append(list[:i], list[i+1:]...)
	})
}

func (s *Store) change(id string, f func([]Entry, int) []Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.entries {
		if e.ID != id {
			continue
		}
		old := s.entries
		s.entries = f(append([]Entry(nil), s.entries...), i)
		if err := s.saveLocked(); err != nil {
			s.entries = old
			return err
		}
		return nil
	}
	return ErrNotFound
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	raw, err := toml.Marshal(fileData{Entry: s.entries})
	if err != nil {
		return fmt.Errorf("encode hotlist: %w", err)
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".hotlist-*")
	if err != nil {
		return fmt.Errorf("write hotlist: %w", err)
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil && !errors.Is(err, fs.ErrPermission) {
		_ = tmp.Close()
		return fmt.Errorf("set permissions of hotlist file: %w", err)
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write hotlist: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write hotlist: %w", err)
	}
	if err := os.Rename(tmp.Name(), s.path); err != nil {
		return fmt.Errorf("replace hotlist file: %w", err)
	}
	return nil
}

func newID() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("create hotlist id: %w", err)
	}
	return hex.EncodeToString(b), nil
}
