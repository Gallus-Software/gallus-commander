package vfs

import (
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"
	"sync"
)

// Panelized shows a list of files from different directories as one directory
// (Midnight Commander calls it "panelize"). Everything except the listing of
// its root is handed to the underlying file system, so the entries can be
// viewed, copied, moved and deleted like any other.
//
// The root is the directory "/". Entering a directory of the list shows the
// real directory; going up from there leaves the list's world for the real
// parent directory.
type Panelized struct {
	base  FS
	label string

	mu      sync.Mutex
	entries []Entry
	paths   map[string]string // shown name -> full path in base
}

// PanelItem is one entry of a Panelized list: its directory and its entry.
type PanelItem struct {
	Dir   string
	Entry Entry
}

// NewPanelized builds a list over base. Names that occur more than once get
// a number, so that every entry can be addressed by its name.
func NewPanelized(base FS, label string, items []PanelItem) *Panelized {
	p := &Panelized{base: base, label: label, paths: make(map[string]string, len(items))}
	for _, it := range items {
		e := it.Entry
		full := base.Join(it.Dir, e.Name)
		name := e.Name
		for n := 2; ; n++ {
			if _, taken := p.paths[name]; !taken {
				break
			}
			name = fmt.Sprintf("%s (%d)", e.Name, n)
		}
		e.Name = name
		p.paths[name] = full
		p.entries = append(p.entries, e)
	}
	sort.SliceStable(p.entries, func(i, j int) bool { return p.entries[i].Name < p.entries[j].Name })
	return p
}

// Base returns the file system the entries live on.
func (p *Panelized) Base() FS { return p.base }

// Label implements Labeler.
func (p *Panelized) Label() string { return p.label }

// ID implements FS: the same as the base, since the files are the same.
func (p *Panelized) ID() string { return p.base.ID() }

// notListed starts the path that Join gives for a name that is not in the list.
// Nothing can be created or found under it.
const notListed = "\x00"

// resolve maps a path of this file system to a path of the base.
func (p *Panelized) resolve(pth string) (string, error) {
	if strings.HasPrefix(pth, notListed) {
		return "", fmt.Errorf("%q is not in the list: %w", strings.TrimPrefix(pth, notListed), fs.ErrPermission)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if full, ok := p.paths[pth]; ok {
		return full, nil
	}
	return pth, nil
}

func (p *Panelized) isRoot(dir string) bool { return dir == "/" }

// List implements FS.
func (p *Panelized) List(dir string) ([]Entry, error) {
	if p.isRoot(dir) {
		p.mu.Lock()
		defer p.mu.Unlock()
		return append([]Entry(nil), p.entries...), nil
	}
	real, err := p.resolve(dir)
	if err != nil {
		return nil, err
	}
	return p.base.List(real)
}

// Stat implements FS.
func (p *Panelized) Stat(pth string) (Entry, error) {
	if p.isRoot(pth) {
		return Entry{Name: "/", IsDir: true, Mode: fs.ModeDir | 0o555}, nil
	}
	real, err := p.resolve(pth)
	if err != nil {
		return Entry{}, fmt.Errorf("stat %q: %w", strings.TrimPrefix(pth, notListed), fs.ErrNotExist)
	}
	return p.base.Stat(real)
}

// Open implements FS.
func (p *Panelized) Open(pth string) (io.ReadCloser, error) {
	real, err := p.resolve(pth)
	if err != nil {
		return nil, err
	}
	return p.base.Open(real)
}

// Create implements FS. New files cannot be made in the list itself.
func (p *Panelized) Create(pth string, perm fs.FileMode) (io.WriteCloser, error) {
	real, err := p.resolve(pth)
	if err != nil {
		return nil, err
	}
	return p.base.Create(real, perm)
}

// Mkdir implements FS.
func (p *Panelized) Mkdir(pth string, perm fs.FileMode) error {
	real, err := p.resolve(pth)
	if err != nil {
		return err
	}
	return p.base.Mkdir(real, perm)
}

// Remove implements FS. A removed entry also disappears from the list.
func (p *Panelized) Remove(pth string) error {
	real, err := p.resolve(pth)
	if err != nil {
		return err
	}
	if err := p.base.Remove(real); err != nil {
		return err
	}
	p.forget(real)
	return nil
}

// Rename implements FS. A renamed entry leaves the list.
func (p *Panelized) Rename(oldPath, newPath string) error {
	from, err := p.resolve(oldPath)
	if err != nil {
		return err
	}
	to, err := p.resolve(newPath)
	if err != nil {
		return err
	}
	if err := p.base.Rename(from, to); err != nil {
		return err
	}
	p.forget(from)
	return nil
}

// forget drops the entry with the given real path (or shown name).
func (p *Panelized) forget(pth string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for name, full := range p.paths {
		if name != pth && full != pth {
			continue
		}
		delete(p.paths, name)
		for i, e := range p.entries {
			if e.Name == name {
				p.entries = append(p.entries[:i], p.entries[i+1:]...)
				break
			}
		}
		return
	}
}

// Join implements FS. Joined to the root, a listed name gives its real path.
func (p *Panelized) Join(elem ...string) string {
	if len(elem) == 2 && p.isRoot(elem[0]) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if full, ok := p.paths[elem[1]]; ok {
			return full
		}
		return notListed + elem[1]
	}
	return p.base.Join(elem...)
}

// Parent implements FS.
func (p *Panelized) Parent(pth string) string {
	if p.isRoot(pth) {
		return pth
	}
	parent := p.base.Parent(pth)
	if parent == pth {
		return "/"
	}
	return parent
}

// IsAbs implements FS.
func (p *Panelized) IsAbs(pth string) bool { return p.isRoot(pth) || p.base.IsAbs(pth) }

// Home implements FS.
func (p *Panelized) Home() (string, error) { return "/", nil }
