package vfs

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Local is the file system of the machine the program runs on.
type Local struct{}

// NewLocal returns the local file system.
func NewLocal() *Local { return &Local{} }

// List implements FS.
func (Local) List(dir string) ([]Entry, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read directory %q: %w", dir, err)
	}
	entries := make([]Entry, 0, len(items))
	for _, item := range items {
		info, err := item.Info()
		if err != nil {
			// The entry vanished between listing and stat; skip it.
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("stat %q: %w", filepath.Join(dir, item.Name()), err)
		}
		entries = append(entries, entryFromInfo(filepath.Join(dir, item.Name()), info))
	}
	return entries, nil
}

// Stat implements FS.
func (Local) Stat(path string) (Entry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", path, err)
	}
	return entryFromInfo(path, info), nil
}

// ID implements FS.
func (Local) ID() string { return "local" }

// Open implements FS.
func (Local) Open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", path, err)
	}
	return f, nil
}

// Create implements FS.
func (Local) Create(path string, perm fs.FileMode) (io.WriteCloser, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return nil, fmt.Errorf("create %q: %w", path, err)
	}
	return f, nil
}

// Mkdir implements FS.
func (Local) Mkdir(path string, perm fs.FileMode) error {
	if err := os.Mkdir(path, perm); err != nil {
		return fmt.Errorf("create directory %q: %w", path, err)
	}
	return nil
}

// Remove implements FS.
func (Local) Remove(path string) error {
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove %q: %w", path, err)
	}
	return nil
}

// Rename implements FS.
func (Local) Rename(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("rename %q to %q: %w", oldPath, newPath, err)
	}
	return nil
}

// IsAbs implements FS.
func (Local) IsAbs(path string) bool { return filepath.IsAbs(path) }

// Join implements FS.
func (Local) Join(elem ...string) string { return filepath.Join(elem...) }

// Parent implements FS.
func (Local) Parent(path string) string { return filepath.Dir(path) }

// Home implements FS.
func (Local) Home() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("determine home directory: %w", err)
	}
	return home, nil
}

func entryFromInfo(fullPath string, info os.FileInfo) Entry {
	e := Entry{
		Name:    info.Name(),
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Mode:    info.Mode(),
		IsDir:   info.IsDir(),
	}
	e.UID, e.GID, e.HasOwner = ownerOf(info)
	if info.Mode()&os.ModeSymlink != 0 {
		e.IsSymlink = true
		// Follow the link to decide whether it behaves like a directory.
		if target, err := os.Stat(fullPath); err == nil {
			e.IsDir = target.IsDir()
		}
	}
	return e
}
