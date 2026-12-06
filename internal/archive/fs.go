package archive

import (
	"archive/tar"
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"guisan/internal/vfs"
)

// FS shows the contents of an archive file as a directory tree. It implements
// vfs.FS, so the panels, copying and deleting work on it like on any other
// file system.
//
// Reading is done from an index built when the archive is mounted. Changes
// (new files, new directories, deletions) are collected in memory and in
// temporary files and written back with Flush, which rewrites the archive
// once for all changes. Renaming inside an archive is not supported; moving
// then falls back to copying and deleting.
//
// Entries that are not plain files or directories (links, devices) and
// entries with unsafe names are not shown, but they are kept when the
// archive is rewritten.
type FS struct {
	host   vfs.FS
	path   string // the archive file in the host file system
	format Format
	label  string
	id     string

	mu    sync.Mutex
	nodes map[string]*node // visible entries by key; "" is the root
	orig  []*node          // all entries of the archive file, in file order
	dirty bool

	// Where the data of the original entries comes from.
	zr       *zip.Reader
	hostFile io.Closer   // the open archive file, when it is read in place
	data     io.ReaderAt // the tar stream, uncompressed
	spooled  *os.File    // temporary copy that data or zr reads from
}

type node struct {
	key       string // path inside the archive without leading or trailing slash
	e         vfs.Entry
	hidden    bool // kept but not shown
	dead      bool // removed or replaced; an original entry that is not written again
	synthetic bool // a directory without its own entry in the archive
	created   bool // a directory made in this session

	zf  *zip.File   // original zip entry
	hdr *tar.Header // original tar entry
	off int64       // start of its data in the tar stream

	stage string // temporary file with new content

	open func() (io.ReadCloser, error) // reads the content of read-only formats
	span bool                          // the content is at off in the spooled stream
}

// Mount reads the index of the archive at archivePath in host. Progress and
// cancelling work like for the other long operations.
func Mount(ctx context.Context, host vfs.FS, archivePath string, opts vfs.Options) (*FS, error) {
	format, ok := Detect(archivePath)
	if !ok {
		return nil, fmt.Errorf("%q is not a supported archive", archivePath)
	}
	name := archivePath
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	f := &FS{
		host: host, path: archivePath, format: format, label: name,
		id: "archive:" + host.ID() + ":" + archivePath,
	}
	if err := f.load(ctx, opts); err != nil {
		f.closeSources()
		return nil, err
	}
	return f, nil
}

// load (re)builds the index from the archive file. The caller holds the lock
// or owns f exclusively.
func (f *FS) load(ctx context.Context, opts vfs.Options) error {
	f.closeSources()
	f.nodes = map[string]*node{"": {key: "", synthetic: true, e: vfs.Entry{IsDir: true, Mode: fs.ModeDir | 0o755}}}
	f.orig = nil
	f.dirty = false
	w := &worker{ctx: ctx, opts: opts}
	e, err := f.host.Stat(f.path)
	if err != nil {
		return fmt.Errorf("archive %q: %w", f.path, err)
	}
	w.prog.Name, w.prog.BytesTotal = f.path, e.Size
	switch f.format {
	case Zip:
		return f.loadZip(w, e)
	case SevenZip:
		return f.loadSevenZip(w, e)
	case ISO:
		return f.loadISO(w, e)
	case Rar, RPM:
		return f.loadSequential(w, e)
	}
	return f.loadTar(w, e)
}

// spool copies in to a new temporary file and returns it.
func spool(w *worker, in io.Reader) (*os.File, error) {
	tmp, err := os.CreateTemp("", "gcom-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create temporary file: %w", err)
	}
	if _, err := w.copy(tmp, in); err != nil {
		name := tmp.Name()
		_ = tmp.Close()
		_ = os.Remove(name)
		return nil, err
	}
	return tmp, nil
}

func (f *FS) loadZip(w *worker, e vfs.Entry) error {
	in, err := f.host.Open(f.path)
	if err != nil {
		return err
	}
	ra, ok := in.(io.ReaderAt)
	size := e.Size
	if ok {
		f.hostFile = in
	} else {
		// A zip file is read from its end, which needs random access.
		defer in.Close()
		tmp, err := spool(w, in)
		if err != nil {
			return err
		}
		f.spooled, ra = tmp, tmp
	}
	f.zr, err = zip.NewReader(ra, size)
	if err != nil {
		return fmt.Errorf("read %q: %w", f.path, err)
	}
	for _, zf := range f.zr.File {
		n := &node{zf: zf}
		mode := zf.Mode()
		key, safe := cleanKey(zf.Name)
		n.key = key
		n.e = vfs.Entry{
			Name: path.Base(key), Size: int64(zf.UncompressedSize64), ModTime: zf.Modified,
			Mode: mode, IsDir: mode.IsDir(),
		}
		n.hidden = !safe || !(mode.IsDir() || mode.IsRegular())
		f.add(n)
	}
	return nil
}

// posReader counts the bytes read through it.
type posReader struct {
	r io.Reader
	n int64
}

func (p *posReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.n += int64(n)
	return n, err
}

func (f *FS) loadTar(w *worker, e vfs.Entry) error {
	in, err := f.host.Open(f.path)
	if err != nil {
		return err
	}
	keep := false // the file stays open as long as the archive is mounted
	defer func() {
		if !keep {
			_ = in.Close()
		}
	}()

	compressed := &posReader{r: in}
	var stream io.Reader = compressed
	ra, direct := in.(io.ReaderAt)
	if f.format == Tar && direct {
		// A plain tar file that can be read in place needs no copy.
		stream = io.NewSectionReader(ra, 0, e.Size)
		f.data = ra
		f.hostFile, keep = in, true
	} else {
		if f.format != Tar {
			plain, release, err := tarStream(f.format, compressed)
			if err != nil {
				return fmt.Errorf("read %q: %w", f.path, err)
			}
			defer release()
			stream = plain
		}
		tmp, err := os.CreateTemp("", "gcom-*.tar")
		if err != nil {
			return fmt.Errorf("create temporary file: %w", err)
		}
		f.spooled, f.data = tmp, tmp
		// The tar reader copies the uncompressed stream while it reads.
		stream = io.TeeReader(stream, tmp)
	}

	pos := &posReader{r: stream}
	tr := tar.NewReader(pos)
	for {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %q: %w", f.path, err)
		}
		if h.Typeflag == tar.TypeGNUSparse {
			return fmt.Errorf("%q has sparse entries, which are not supported", f.path)
		}
		mode := h.FileInfo().Mode()
		isDir := h.Typeflag == tar.TypeDir
		isReg := h.Typeflag == tar.TypeReg
		key, safe := cleanKey(h.Name)
		n := &node{key: key, hdr: h, off: pos.n}
		n.e = vfs.Entry{Name: path.Base(key), Size: h.Size, ModTime: h.ModTime, Mode: mode, IsDir: isDir}
		n.hidden = !safe || !(isDir || isReg)
		f.add(n)
		if direct && f.format == Tar {
			w.prog.BytesDone = pos.n
		} else {
			w.prog.BytesDone = compressed.n
		}
		w.emit()
	}
}

// cleanKey turns an entry name into a key. It reports false for names that
// are unsafe or empty.
func cleanKey(name string) (string, bool) {
	n := strings.ReplaceAll(name, "\\", "/")
	n = strings.TrimSuffix(n, "/")
	for strings.HasPrefix(n, "./") {
		n = n[2:]
	}
	n = strings.TrimLeft(n, "/")
	if n == "" || n == "." {
		return "", false
	}
	for _, part := range strings.Split(n, "/") {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return n, true
}

// keyOf maps a path of this file system to a key.
func keyOf(p string) string {
	return strings.Trim(path.Clean("/"+strings.ReplaceAll(p, "\\", "/")), "/")
}

func parentKey(key string) string {
	if i := strings.LastIndex(key, "/"); i >= 0 {
		return key[:i]
	}
	return ""
}

// add records an entry read from the archive file.
func (f *FS) add(n *node) {
	f.orig = append(f.orig, n)
	if n.hidden {
		return
	}
	f.put(n)
}

// put makes n the visible entry for its key, creating missing parents.
func (f *FS) put(n *node) {
	for p := parentKey(n.key); p != ""; p = parentKey(p) {
		if _, ok := f.nodes[p]; ok {
			break
		}
		f.nodes[p] = &node{key: p, synthetic: true, e: vfs.Entry{Name: path.Base(p), IsDir: true, Mode: fs.ModeDir | 0o755}}
	}
	if old, ok := f.nodes[n.key]; ok {
		f.discard(old)
	}
	f.nodes[n.key] = n
}

// discard drops an entry that is replaced or removed.
func (f *FS) discard(n *node) {
	n.dead = true
	if n.stage != "" {
		_ = os.Remove(n.stage)
		n.stage = ""
	}
}

func (f *FS) closeSources() {
	if f.hostFile != nil {
		_ = f.hostFile.Close()
		f.hostFile = nil
	}
	if f.spooled != nil {
		name := f.spooled.Name()
		_ = f.spooled.Close()
		_ = os.Remove(name)
		f.spooled = nil
	}
	f.zr, f.data = nil, nil
}

// Close releases the archive file and removes temporary files. Changes that
// were not written with Flush are lost.
func (f *FS) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, n := range f.nodes {
		if n.stage != "" {
			_ = os.Remove(n.stage)
			n.stage = ""
		}
	}
	f.closeSources()
	return nil
}

// Dirty reports whether there are changes that Flush has not written yet.
func (f *FS) Dirty() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.dirty
}

// ArchivePath is the path of the archive file in its own file system.
func (f *FS) ArchivePath() string { return f.path }

// ---- vfs.FS ----

// ID implements vfs.FS.
func (f *FS) ID() string { return f.id }

// Label implements vfs.Labeler: the name of the archive file.
func (f *FS) Label() string { return f.label }

// List implements vfs.FS.
func (f *FS) List(dir string) ([]vfs.Entry, error) {
	key := keyOf(dir)
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.nodes[key]
	if !ok || !d.e.IsDir {
		return nil, fmt.Errorf("list %q: %w", dir, fs.ErrNotExist)
	}
	var out []vfs.Entry
	for k, n := range f.nodes {
		if k != "" && parentKey(k) == key {
			out = append(out, n.e)
		}
	}
	return out, nil
}

// Stat implements vfs.FS.
func (f *FS) Stat(p string) (vfs.Entry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.nodes[keyOf(p)]
	if !ok {
		return vfs.Entry{}, fmt.Errorf("stat %q: %w", p, fs.ErrNotExist)
	}
	return n.e, nil
}

// Open implements vfs.FS.
func (f *FS) Open(p string) (io.ReadCloser, error) {
	f.mu.Lock()
	n, ok := f.nodes[keyOf(p)]
	var zr *zip.Reader
	var data io.ReaderAt
	if ok {
		zr, data = f.zr, f.data
	}
	f.mu.Unlock()
	switch {
	case !ok:
		return nil, fmt.Errorf("open %q: %w", p, fs.ErrNotExist)
	case n.e.IsDir:
		return nil, fmt.Errorf("open %q: is a directory", p)
	case n.open != nil:
		rc, err := n.open()
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", p, err)
		}
		return rc, nil
	case n.stage != "":
		return os.Open(n.stage)
	case n.zf != nil && zr != nil:
		rc, err := n.zf.Open()
		if err != nil {
			return nil, fmt.Errorf("open %q: %w", p, err)
		}
		return rc, nil
	case (n.hdr != nil || n.span) && data != nil:
		return io.NopCloser(io.NewSectionReader(data, n.off, n.e.Size)), nil
	}
	return nil, fmt.Errorf("open %q: the archive is not available", p)
}

// stagedFile collects the content of a file written into the archive.
type stagedFile struct {
	*os.File
	fs   *FS
	key  string
	perm fs.FileMode
}

// Close finishes the file and makes it part of the archive.
func (s *stagedFile) Close() error {
	name := s.File.Name()
	if err := s.File.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("write %q: %w", s.key, err)
	}
	info, err := os.Stat(name)
	if err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("write %q: %w", s.key, err)
	}
	n := &node{
		key: s.key, stage: name,
		e: vfs.Entry{Name: path.Base(s.key), Size: info.Size(), ModTime: time.Now(), Mode: s.perm.Perm()},
	}
	s.fs.mu.Lock()
	s.fs.put(n)
	s.fs.dirty = true
	s.fs.mu.Unlock()
	return nil
}

// Create implements vfs.FS. The content is kept in a temporary file until
// Flush writes it into the archive.
func (f *FS) Create(p string, perm fs.FileMode) (io.WriteCloser, error) {
	if f.format.ReadOnly() {
		return nil, fmt.Errorf("create %q: %w", p, ErrReadOnly)
	}
	key := keyOf(p)
	if key == "" {
		return nil, fmt.Errorf("create %q: not a file name", p)
	}
	f.mu.Lock()
	parent, ok := f.nodes[parentKey(key)]
	existing := f.nodes[key]
	f.mu.Unlock()
	if !ok || !parent.e.IsDir {
		return nil, fmt.Errorf("create %q: %w", p, fs.ErrNotExist)
	}
	if existing != nil && existing.e.IsDir {
		return nil, fmt.Errorf("create %q: is a directory", p)
	}
	tmp, err := os.CreateTemp("", "gcom-stage-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary file: %w", err)
	}
	return &stagedFile{File: tmp, fs: f, key: key, perm: perm}, nil
}

// Mkdir implements vfs.FS.
func (f *FS) Mkdir(p string, perm fs.FileMode) error {
	if f.format.ReadOnly() {
		return fmt.Errorf("create directory %q: %w", p, ErrReadOnly)
	}
	key := keyOf(p)
	f.mu.Lock()
	defer f.mu.Unlock()
	if key == "" {
		return fmt.Errorf("create directory %q: %w", p, fs.ErrExist)
	}
	if _, ok := f.nodes[key]; ok {
		return fmt.Errorf("create directory %q: %w", p, fs.ErrExist)
	}
	if parent, ok := f.nodes[parentKey(key)]; !ok || !parent.e.IsDir {
		return fmt.Errorf("create directory %q: %w", p, fs.ErrNotExist)
	}
	f.put(&node{key: key, created: true, e: vfs.Entry{Name: path.Base(key), ModTime: time.Now(), IsDir: true, Mode: fs.ModeDir | perm.Perm()}})
	f.dirty = true
	return nil
}

// Remove implements vfs.FS. A directory must be empty.
func (f *FS) Remove(p string) error {
	if f.format.ReadOnly() {
		return fmt.Errorf("remove %q: %w", p, ErrReadOnly)
	}
	key := keyOf(p)
	f.mu.Lock()
	defer f.mu.Unlock()
	n, ok := f.nodes[key]
	if !ok || key == "" {
		return fmt.Errorf("remove %q: %w", p, fs.ErrNotExist)
	}
	if n.e.IsDir {
		for k := range f.nodes {
			if k != "" && parentKey(k) == key {
				return fmt.Errorf("remove %q: directory not empty", p)
			}
		}
	}
	f.discard(n)
	delete(f.nodes, key)
	if !n.synthetic {
		f.dirty = true
	}
	return nil
}

// ErrRenameUnsupported is returned by Rename; moving then copies and deletes.
var ErrRenameUnsupported = errors.New("renaming inside an archive is not supported")

// Rename implements vfs.FS. It is not supported inside archives.
func (f *FS) Rename(oldPath, newPath string) error {
	return fmt.Errorf("rename %q: %w", oldPath, ErrRenameUnsupported)
}

// Join implements vfs.FS.
func (*FS) Join(elem ...string) string { return path.Join(elem...) }

// Parent implements vfs.FS.
func (*FS) Parent(p string) string { return path.Dir(p) }

// IsAbs implements vfs.FS.
func (*FS) IsAbs(p string) bool { return path.IsAbs(p) }

// Home implements vfs.FS: the top of the archive.
func (*FS) Home() (string, error) { return "/", nil }

// ---- writing the archive back ----

// Flush writes the changes into the archive file. The archive is rewritten
// as a whole: first into a new file next to it, which then replaces the old
// one, and the index is read again. Without changes it does nothing.
func (f *FS) Flush(ctx context.Context, opts vfs.Options) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.dirty {
		return nil
	}
	w := &worker{ctx: ctx, opts: opts}
	w.prog.Name = f.path

	out, err := os.CreateTemp("", "gcom-out-*"+f.format.Ext())
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	outName := out.Name()
	defer os.Remove(outName)
	if err := f.rewrite(w, out); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close temporary archive: %w", err)
	}

	// Upload next to the archive; the original is only touched afterwards.
	oldEntry, statErr := f.host.Stat(f.path)
	perm := fs.FileMode(0o644)
	if statErr == nil {
		perm = oldEntry.Mode.Perm() | 0o600
	}
	newPath := f.path + ".gcom-new"
	in, err := os.Open(outName)
	if err == nil {
		if info, serr := in.Stat(); serr == nil {
			w.prog.BytesDone, w.prog.BytesTotal = 0, info.Size()
		}
	}
	if err != nil {
		return fmt.Errorf("open temporary archive: %w", err)
	}
	defer in.Close()
	dst, err := f.host.Create(newPath, perm)
	if err != nil {
		return fmt.Errorf("write %q: %w", newPath, err)
	}
	_, copyErr := w.copy(dst, in)
	closeErr := dst.Close()
	if copyErr == nil && closeErr != nil {
		copyErr = fmt.Errorf("close %q: %w", newPath, closeErr)
	}
	if copyErr != nil {
		_ = f.host.Remove(newPath)
		return copyErr
	}

	// The old archive may be open (Windows cannot replace an open file).
	f.closeSources()
	var swapErr error
	if err := f.host.Remove(f.path); err != nil {
		_ = f.host.Remove(newPath)
		swapErr = fmt.Errorf("replace %q: %w", f.path, err)
	} else if err := f.host.Rename(newPath, f.path); err != nil {
		swapErr = fmt.Errorf("the new archive was saved as %q, but renaming it failed: %w", newPath, err)
	}
	for _, n := range f.nodes {
		if n.stage != "" {
			_ = os.Remove(n.stage)
			n.stage = ""
		}
	}
	if swapErr != nil {
		return swapErr
	}
	return f.load(ctx, vfs.Options{})
}

// added lists the entries that are new in this session, parents first.
func (f *FS) added() []*node {
	var out []*node
	for _, n := range f.nodes {
		if n.stage != "" || n.created {
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

func (f *FS) rewrite(w *worker, out io.Writer) error {
	added := f.added()
	for _, n := range f.orig {
		if !n.dead && !n.e.IsDir {
			w.prog.BytesTotal += n.e.Size
		}
	}
	for _, n := range added {
		w.prog.BytesTotal += n.e.Size
	}
	if f.format == Zip {
		return f.rewriteZip(w, out, added)
	}
	return f.rewriteTar(w, out, added)
}

func (f *FS) rewriteZip(w *worker, out io.Writer, added []*node) error {
	zw := zip.NewWriter(out)
	for _, n := range f.orig {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if n.dead {
			continue
		}
		// The compressed data is copied as it is.
		if err := zw.Copy(n.zf); err != nil {
			return fmt.Errorf("copy %q: %w", n.zf.Name, err)
		}
		w.prog.BytesDone += n.e.Size
		w.emit()
	}
	for _, n := range added {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if n.e.IsDir {
			h := &zip.FileHeader{Name: n.key + "/", Method: zip.Store, Modified: n.e.ModTime}
			h.SetMode(fs.ModeDir | n.e.Mode.Perm())
			if _, err := zw.CreateHeader(h); err != nil {
				return fmt.Errorf("add %q: %w", n.key, err)
			}
			continue
		}
		h := &zip.FileHeader{Name: n.key, Method: zip.Deflate, Modified: n.e.ModTime}
		h.SetMode(n.e.Mode.Perm())
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return fmt.Errorf("add %q: %w", n.key, err)
		}
		if err := copyStaged(w, fw, n); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("finish archive: %w", err)
	}
	return nil
}

func (f *FS) rewriteTar(w *worker, out io.Writer, added []*node) error {
	target, closeCompression, err := compressWriter(f.format, out)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(target)
	for _, n := range f.orig {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if n.dead {
			continue
		}
		h := *n.hdr
		if err := tw.WriteHeader(&h); err != nil {
			return fmt.Errorf("copy %q: %w", n.hdr.Name, err)
		}
		if h.Typeflag == tar.TypeReg && h.Size > 0 {
			w.prog.Name = n.hdr.Name
			if _, err := w.copy(tw, io.NewSectionReader(f.data, n.off, h.Size)); err != nil {
				return err
			}
		}
	}
	for _, n := range added {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		if n.e.IsDir {
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: n.key + "/", Mode: int64(n.e.Mode.Perm()), ModTime: n.e.ModTime}); err != nil {
				return fmt.Errorf("add %q: %w", n.key, err)
			}
			continue
		}
		info, err := os.Stat(n.stage)
		if err != nil {
			return fmt.Errorf("add %q: %w", n.key, err)
		}
		h := &tar.Header{Typeflag: tar.TypeReg, Name: n.key, Size: info.Size(), Mode: int64(n.e.Mode.Perm()), ModTime: n.e.ModTime}
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("add %q: %w", n.key, err)
		}
		if err := copyStaged(w, tw, n); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("finish archive: %w", err)
	}
	if err := closeCompression(); err != nil {
		return fmt.Errorf("finish archive: %w", err)
	}
	return nil
}

// copyStaged writes the content of a new file.
func copyStaged(w *worker, out io.Writer, n *node) error {
	in, err := os.Open(n.stage)
	if err != nil {
		return fmt.Errorf("add %q: %w", n.key, err)
	}
	defer in.Close()
	w.prog.Name = n.key
	_, err = w.copy(out, in)
	return err
}
