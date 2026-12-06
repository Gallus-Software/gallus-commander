package archive

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/bodgit/sevenzip"
	"github.com/kdomanski/iso9660"
	"github.com/nwaples/rardecode/v2"

	"guisan/internal/vfs"
)

// randomAccess opens the archive file for reading at any position: in place
// when the file system allows it, otherwise through a temporary copy.
func (f *FS) randomAccess(w *worker, e vfs.Entry) (io.ReaderAt, error) {
	in, err := f.host.Open(f.path)
	if err != nil {
		return nil, err
	}
	if ra, ok := in.(io.ReaderAt); ok {
		f.hostFile = in
		return ra, nil
	}
	defer in.Close()
	tmp, err := spool(w, in)
	if err != nil {
		return nil, err
	}
	f.spooled = tmp
	return tmp, nil
}

func (f *FS) loadSevenZip(w *worker, e vfs.Entry) error {
	ra, err := f.randomAccess(w, e)
	if err != nil {
		return err
	}
	r, err := sevenzip.NewReader(ra, e.Size)
	if err != nil {
		return fmt.Errorf("read %q: %w", f.path, err)
	}
	for _, zf := range r.File {
		zf := zf
		info := zf.FileInfo()
		mode := info.Mode()
		isDir := info.IsDir()
		key, safe := cleanKey(zf.Name)
		n := &node{key: key}
		n.e = vfs.Entry{Name: path.Base(key), Size: int64(zf.UncompressedSize), ModTime: zf.Modified, Mode: mode, IsDir: isDir}
		n.hidden = !safe || !(isDir || mode.IsRegular())
		if !isDir {
			n.open = zf.Open
		}
		f.add(n)
	}
	return nil
}

// isoName turns an ISO 9660 file name into the name people expect: the
// version number (";1") and a trailing dot go away.
func isoName(name string) string {
	if i := strings.LastIndex(name, ";"); i > 0 {
		if _, err := strconv.Atoi(name[i+1:]); err == nil {
			name = name[:i]
		}
	}
	return strings.TrimSuffix(name, ".")
}

func (f *FS) loadISO(w *worker, e vfs.Entry) error {
	ra, err := f.randomAccess(w, e)
	if err != nil {
		return err
	}
	img, err := iso9660.OpenImage(ra)
	if err != nil {
		return fmt.Errorf("read %q: %w", f.path, err)
	}
	root, err := img.RootDir()
	if err != nil {
		return fmt.Errorf("read %q: %w", f.path, err)
	}
	var walk func(dir *iso9660.File, prefix string, depth int) error
	walk = func(dir *iso9660.File, prefix string, depth int) error {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if depth > 64 {
			return nil
		}
		children, err := dir.GetChildren()
		if err != nil {
			return fmt.Errorf("read %q: %w", f.path, err)
		}
		for _, c := range children {
			c := c
			name := isoName(c.Name())
			key, safe := cleanKey(prefix + name)
			n := &node{key: key}
			mode := c.Mode()
			n.e = vfs.Entry{Name: path.Base(key), Size: c.Size(), ModTime: c.ModTime(), Mode: mode, IsDir: c.IsDir()}
			n.hidden = !safe || !(c.IsDir() || mode.IsRegular())
			if !c.IsDir() {
				n.open = func() (io.ReadCloser, error) { return io.NopCloser(c.Reader()), nil }
			}
			f.add(n)
			if c.IsDir() && safe {
				if err := walk(c, key+"/", depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(root, "", 0)
}

// loadSequential reads a format that can only be read from the start (rar,
// rpm) once and keeps the file contents in one temporary file, so that single
// files can be taken out afterwards.
func (f *FS) loadSequential(w *worker, e vfs.Entry) error {
	in, err := f.host.Open(f.path)
	if err != nil {
		return err
	}
	defer in.Close()
	compressed := &posReader{r: in}

	var next func() (seqEntry, io.Reader, error)
	switch f.format {
	case Rar:
		rr, err := rardecode.NewReader(compressed)
		if err != nil {
			return fmt.Errorf("read %q: %w", f.path, err)
		}
		next = func() (seqEntry, io.Reader, error) {
			h, err := rr.Next()
			if err != nil {
				return seqEntry{}, nil, err
			}
			if h.Encrypted || h.HeaderEncrypted {
				return seqEntry{}, nil, ErrEncrypted
			}
			mode := h.Mode().Perm()
			if h.IsDir {
				mode |= fs.ModeDir
			}
			return seqEntry{name: h.Name, isDir: h.IsDir, regular: !h.IsDir && h.LinkType == 0, mode: mode, mod: h.ModificationTime}, rr, nil
		}
	default: // RPM
		stream, release, err := rpmPayload(compressed)
		if err != nil {
			return fmt.Errorf("read %q: %w", f.path, err)
		}
		defer release()
		next = (&cpioReader{r: stream}).next
	}

	tmp, err := os.CreateTemp("", "gcom-*.seq")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	f.spooled, f.data = tmp, tmp
	var off int64
	for {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		ent, r, err := next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %q: %w", f.path, err)
		}
		key, safe := cleanKey(ent.name)
		n := &node{key: key}
		n.e = vfs.Entry{Name: path.Base(key), ModTime: ent.mod, Mode: ent.mode, IsDir: ent.isDir}
		n.hidden = !safe || !(ent.isDir || ent.regular)
		if ent.regular && safe {
			w.prog.Name = ent.name
			copied, err := w.copy(tmp, r)
			if err != nil {
				return err
			}
			n.span, n.off, n.e.Size = true, off, copied
			off += copied
		}
		f.add(n)
		w.prog.BytesDone = compressed.n
		w.emit()
	}
}
