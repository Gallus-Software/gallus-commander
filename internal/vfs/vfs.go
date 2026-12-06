// Package vfs defines the file system interface shared by local and remote
// file systems. The UI only talks to this interface and knows nothing about
// protocol details.
package vfs

import (
	"io"
	"io/fs"
	"time"
)

// Entry describes one item of a directory listing.
type Entry struct {
	Name      string
	Size      int64
	ModTime   time.Time
	Mode      fs.FileMode
	IsDir     bool // true for directories and for symlinks pointing to directories
	IsSymlink bool

	// UID and GID are the numeric owner and group when HasOwner is set.
	UID, GID int
	HasOwner bool
}

// FS is the common interface for all file systems.
type FS interface {
	// ID identifies the file system. Two values with the same ID address the
	// same files, so a move between them can be a plain rename.
	ID() string

	// List returns the entries of a directory, without "." and "..".
	// The order is unspecified; use Sort to order the result.
	List(dir string) ([]Entry, error)
	// Stat returns information about a single path without following a
	// final symbolic link. Errors for missing paths satisfy
	// errors.Is(err, fs.ErrNotExist).
	Stat(path string) (Entry, error)

	// Open opens a file for reading.
	Open(path string) (io.ReadCloser, error)
	// Create creates or truncates a file for writing.
	Create(path string, perm fs.FileMode) (io.WriteCloser, error)
	// Mkdir creates one directory; the parent must exist.
	Mkdir(path string, perm fs.FileMode) error
	// Remove removes a file, a symbolic link or an empty directory.
	Remove(path string) error
	// Rename moves a file or directory inside the same file system.
	Rename(oldPath, newPath string) error

	// Join joins path elements using the separator of this file system.
	Join(elem ...string) string
	// Parent returns the parent directory. For a root it returns the root itself.
	Parent(path string) string
	// IsAbs reports whether path is absolute.
	IsAbs(path string) bool
	// Home returns the start directory of the user.
	Home() (string, error)
}
