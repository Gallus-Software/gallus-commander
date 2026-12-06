package vfs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
)

// Chmoder is implemented by file systems that can change permissions.
type Chmoder interface {
	// Chmod sets the permission bits, including setuid, setgid and sticky.
	Chmod(path string, mode fs.FileMode) error
}

// Chowner is implemented by file systems that can change the owner.
type Chowner interface {
	// Chown sets owner and group; the ids must both be given (not -1).
	Chown(path string, uid, gid int) error
	// LookupUser and LookupGroup turn a name or a number into an id.
	LookupUser(name string) (int, error)
	LookupGroup(name string) (int, error)
	// UserName and GroupName give the name of an id, or its number as text
	// when the name is not known.
	UserName(uid int) string
	GroupName(gid int) string
}

// AttrSpec says what SetAttrs changes. A nil field stays as it is.
type AttrSpec struct {
	Mode *fs.FileMode
	UID  *int
	GID  *int
	// Recursive also changes everything below directories.
	Recursive bool
}

// ErrAttrsUnsupported is returned when a file system cannot change what was asked.
var ErrAttrsUnsupported = errors.New("this file system cannot change that")

// ParseMode reads an octal permission such as "755" or "4755" and returns it
// as a file mode with setuid, setgid and sticky bits mapped.
func ParseMode(s string) (fs.FileMode, error) {
	n, err := strconv.ParseUint(s, 8, 32)
	if err != nil || n > 0o7777 {
		return 0, fmt.Errorf("%q is not an octal permission between 0 and 7777", s)
	}
	mode := fs.FileMode(n & 0o777)
	if n&0o4000 != 0 {
		mode |= fs.ModeSetuid
	}
	if n&0o2000 != 0 {
		mode |= fs.ModeSetgid
	}
	if n&0o1000 != 0 {
		mode |= fs.ModeSticky
	}
	return mode, nil
}

// FormatMode is the inverse of ParseMode: the octal digits of a mode, with a
// fourth digit only when a special bit is set.
func FormatMode(m fs.FileMode) string {
	n := uint32(m.Perm())
	if m&fs.ModeSetuid != 0 {
		n |= 0o4000
	}
	if m&fs.ModeSetgid != 0 {
		n |= 0o2000
	}
	if m&fs.ModeSticky != 0 {
		n |= 0o1000
	}
	if n > 0o777 {
		return fmt.Sprintf("%04o", n)
	}
	return fmt.Sprintf("%03o", n)
}

// SymbolicMode renders permissions like ls does, for example "rwxr-xr-x".
func SymbolicMode(m fs.FileMode) string {
	b := []byte("---------")
	for i := 0; i < 9; i++ {
		if m.Perm()&(1<<uint(8-i)) != 0 {
			b[i] = "rwx"[i%3]
		}
	}
	if m&fs.ModeSetuid != 0 {
		b[2] = map[byte]byte{'x': 's', '-': 'S'}[b[2]]
	}
	if m&fs.ModeSetgid != 0 {
		b[5] = map[byte]byte{'x': 's', '-': 'S'}[b[5]]
	}
	if m&fs.ModeSticky != 0 {
		b[8] = map[byte]byte{'x': 't', '-': 'T'}[b[8]]
	}
	return string(b)
}

// SetAttrs changes permissions and owner of the paths, and of everything
// below them when spec.Recursive is set. Symbolic links are left alone, as
// changing them would change what they point to. Children are handled before
// their directory, so that taking away the right to enter a directory does
// not stop the work.
func SetAttrs(ctx context.Context, fsys FS, paths []string, spec AttrSpec, opts Options) (Result, error) {
	j := newJob(ctx, fsys, nil, opts, false)
	var chmod Chmoder
	var chown Chowner
	if spec.Mode != nil {
		c, ok := fsys.(Chmoder)
		if !ok {
			return j.res, fmt.Errorf("permissions: %w", ErrAttrsUnsupported)
		}
		chmod = c
	}
	if spec.UID != nil || spec.GID != nil {
		c, ok := fsys.(Chowner)
		if !ok {
			return j.res, fmt.Errorf("owner: %w", ErrAttrsUnsupported)
		}
		chown = c
	}
	entries := make([]Entry, len(paths))
	for i, p := range paths {
		e, err := fsys.Stat(p)
		if err != nil {
			return j.res, fmt.Errorf("change %q: %w", p, err)
		}
		entries[i] = e
		if err := j.countDelete(p, flatten(e, spec.Recursive)); err != nil {
			return j.res, err
		}
	}
	for i, p := range paths {
		if err := j.applyAttrs(p, entries[i], spec, chmod, chown); err != nil {
			return j.res, err
		}
	}
	return j.res, nil
}

// flatten makes countDelete count a directory as one entry unless the work
// is recursive.
func flatten(e Entry, recursive bool) Entry {
	if !recursive {
		e.IsDir = false
	}
	return e
}

func (j *job) applyAttrs(path string, e Entry, spec AttrSpec, chmod Chmoder, chown Chowner) error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	j.prog.Name = path
	if spec.Recursive && e.IsDir && !e.IsSymlink {
		children, err := j.src.List(path)
		if err != nil {
			return fmt.Errorf("list %q: %w", path, err)
		}
		for _, c := range children {
			if err := j.applyAttrs(j.src.Join(path, c.Name), c, spec, chmod, chown); err != nil {
				return err
			}
		}
	}
	if !e.IsSymlink {
		if chmod != nil {
			if err := chmod.Chmod(path, *spec.Mode); err != nil {
				return err
			}
		}
		if chown != nil {
			uid, gid := -1, -1
			if spec.UID != nil {
				uid = *spec.UID
			}
			if spec.GID != nil {
				gid = *spec.GID
			}
			if uid < 0 || gid < 0 {
				// Some protocols set both at once; keep the one not asked for.
				if !e.HasOwner {
					return fmt.Errorf("change owner of %q: the current owner is not known", path)
				}
				if uid < 0 {
					uid = e.UID
				}
				if gid < 0 {
					gid = e.GID
				}
			}
			if err := chown.Chown(path, uid, gid); err != nil {
				return err
			}
		}
	}
	j.prog.FilesDone++
	j.emit()
	return nil
}
