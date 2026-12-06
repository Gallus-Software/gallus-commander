// Package archive packs files into zip, tar and tar.gz archives and unpacks
// them again. It reads and writes through the vfs interface, so archives can
// be made from and written to local and remote file systems alike.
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

	"guisan/internal/vfs"
)

// Format is an archive format.
type Format int

// The supported formats.
const (
	Zip Format = iota
	TarGz
	Tar
	TarBz2
	TarXz
	TarZst
	// The formats below can be read but not written.
	SevenZip
	Rar
	ISO
	Deb
	RPM
)

// Formats lists the formats in display order.
var Formats = []Format{TarGz, Tar, Zip, TarBz2, TarXz, TarZst}

// Ext returns the file name extension of the format, with the dot.
func (f Format) Ext() string {
	switch f {
	case TarGz:
		return ".tar.gz"
	case Tar:
		return ".tar"
	case TarBz2:
		return ".tar.bz2"
	case TarXz:
		return ".tar.xz"
	case TarZst:
		return ".tar.zst"
	case SevenZip:
		return ".7z"
	case Rar:
		return ".rar"
	case ISO:
		return ".iso"
	case Deb:
		return ".deb"
	case RPM:
		return ".rpm"
	default:
		return ".zip"
	}
}

// Detect finds the format from a file name.
func Detect(name string) (Format, bool) {
	lower := strings.ToLower(name)
	for _, d := range detectTable {
		if strings.HasSuffix(lower, d.ext) {
			return d.format, true
		}
	}
	return 0, false
}

var detectTable = []struct {
	ext    string
	format Format
}{
	{".zip", Zip},
	{".tar.gz", TarGz}, {".tgz", TarGz},
	{".tar.bz2", TarBz2}, {".tbz2", TarBz2}, {".tbz", TarBz2},
	{".tar.xz", TarXz}, {".txz", TarXz},
	{".tar.zst", TarZst}, {".tzst", TarZst},
	{".tar", Tar},
	{".7z", SevenZip}, {".rar", Rar}, {".iso", ISO}, {".deb", Deb}, {".rpm", RPM},
}

// StripExt removes the extension of an archive name, if it has one.
func StripExt(name string) string {
	lower := strings.ToLower(name)
	for _, d := range detectTable {
		if strings.HasSuffix(lower, d.ext) {
			return name[:len(name)-len(d.ext)]
		}
	}
	return name
}

const bufferSize = 256 * 1024

// worker holds what packing and unpacking have in common: cancelling,
// progress and the answer to overwrite questions.
type worker struct {
	ctx  context.Context
	opts vfs.Options
	prog vfs.Progress
	res  vfs.Result

	policy    vfs.Decision
	hasPolicy bool
}

func (w *worker) emit() {
	if w.opts.OnProgress != nil {
		w.opts.OnProgress(w.prog)
	}
}

// copy streams r to out, checking for cancellation and reporting progress.
func (w *worker) copy(out io.Writer, in io.Reader) (int64, error) {
	buf := make([]byte, bufferSize)
	var total int64
	for {
		if err := w.ctx.Err(); err != nil {
			return total, err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return total, fmt.Errorf("write %q: %w", w.prog.Name, werr)
			}
			total += int64(n)
			w.prog.FileDone += int64(n)
			w.prog.BytesDone += int64(n)
			w.emit()
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, fmt.Errorf("read %q: %w", w.prog.Name, rerr)
		}
	}
}

// decide asks what to do with an existing target. It returns true when the
// target is to be overwritten.
func (w *worker) decide(src, existing vfs.Entry, dstPath string) (bool, error) {
	if w.hasPolicy {
		return w.policy == vfs.Overwrite, nil
	}
	if w.opts.Resolve == nil {
		return true, nil
	}
	switch d := w.opts.Resolve(src, existing, dstPath); d {
	case vfs.OverwriteAll:
		w.policy, w.hasPolicy = vfs.Overwrite, true
		return true, nil
	case vfs.SkipAll:
		w.policy, w.hasPolicy = vfs.Skip, true
		return false, nil
	case vfs.Cancel:
		return false, vfs.ErrCancelled
	case vfs.Skip:
		return false, nil
	default:
		return true, nil
	}
}

// Pack writes the entries names of directory srcDir into the archive at
// archivePath. Directories are packed with everything below them. Symbolic
// links to directories are not followed and are reported in Result.Skipped.
// The archive itself is left out when it lies inside what is packed. A
// partly written archive is removed again when packing fails or is cancelled.
func Pack(ctx context.Context, src vfs.FS, srcDir string, names []string, dst vfs.FS, archivePath string, format Format, opts vfs.Options) (vfs.Result, error) {
	w := &worker{ctx: ctx, opts: opts}
	p := &packer{worker: w, src: src, dst: dst, archivePath: archivePath}

	entries := make([]vfs.Entry, len(names))
	for i, name := range names {
		full := src.Join(srcDir, name)
		e, err := src.Stat(full)
		if err != nil {
			return w.res, fmt.Errorf("source %q: %w", full, err)
		}
		entries[i] = e
		if err := p.count(full, e); err != nil {
			return w.res, err
		}
	}

	existing, err := dst.Stat(archivePath)
	switch {
	case err == nil:
		if existing.IsDir {
			return w.res, fmt.Errorf("target %q exists and is a directory", archivePath)
		}
		overwrite, derr := w.decide(vfs.Entry{Name: path.Base(archivePath)}, existing, archivePath)
		if derr != nil {
			return w.res, derr
		}
		if !overwrite {
			return w.res, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return w.res, fmt.Errorf("check %q: %w", archivePath, err)
	}

	out, err := dst.Create(archivePath, 0o644)
	if err != nil {
		return w.res, fmt.Errorf("create archive %q: %w", archivePath, err)
	}
	werr := p.write(out, format, srcDir, names, entries)
	if werr != nil {
		_ = out.Close()
		if rmErr := dst.Remove(archivePath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return w.res, fmt.Errorf("%w (and removing the partial archive failed: %v)", werr, rmErr)
		}
		return w.res, werr
	}
	if err := out.Close(); err != nil {
		_ = dst.Remove(archivePath)
		return w.res, fmt.Errorf("close archive %q: %w", archivePath, err)
	}
	return w.res, nil
}

// packer writes entries into one archive.
type packer struct {
	*worker
	src, dst    vfs.FS
	archivePath string

	// add writes one entry; set by write.
	addDir  func(rel string, e vfs.Entry) error
	addFile func(rel string, e vfs.Entry) (io.Writer, error)
}

// isArchive reports whether full is the archive being written.
func (p *packer) isArchive(full string) bool {
	return p.src.ID() == p.dst.ID() && p.src.Join(full) == p.dst.Join(p.archivePath)
}

// count adds the size of a tree to the progress totals.
func (p *packer) count(full string, e vfs.Entry) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if p.isArchive(full) || (e.IsDir && e.IsSymlink) {
		return nil
	}
	if !e.IsDir {
		p.prog.FilesTotal++
		p.prog.BytesTotal += e.Size
		return nil
	}
	children, err := p.src.List(full)
	if err != nil {
		return fmt.Errorf("scan %q: %w", full, err)
	}
	for _, c := range children {
		if err := p.count(p.src.Join(full, c.Name), c); err != nil {
			return err
		}
	}
	return nil
}

func (p *packer) write(out io.Writer, format Format, srcDir string, names []string, entries []vfs.Entry) error {
	var finish func() error
	switch format {
	case Zip:
		zw := zip.NewWriter(out)
		p.addDir = func(rel string, e vfs.Entry) error {
			h := &zip.FileHeader{Name: rel + "/", Method: zip.Store, Modified: e.ModTime}
			h.SetMode(fs.ModeDir | e.Mode.Perm())
			_, err := zw.CreateHeader(h)
			return err
		}
		p.addFile = func(rel string, e vfs.Entry) (io.Writer, error) {
			h := &zip.FileHeader{Name: rel, Method: zip.Deflate, Modified: e.ModTime}
			h.SetMode(e.Mode.Perm())
			return zw.CreateHeader(h)
		}
		finish = zw.Close
	case TarGz, Tar, TarBz2, TarXz, TarZst:
		target, closeCompression, err := compressWriter(format, out)
		if err != nil {
			return err
		}
		tw := tar.NewWriter(target)
		p.addDir = func(rel string, e vfs.Entry) error {
			return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: rel + "/", Mode: int64(e.Mode.Perm()), ModTime: e.ModTime})
		}
		p.addFile = func(rel string, e vfs.Entry) (io.Writer, error) {
			err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: rel, Size: e.Size, Mode: int64(e.Mode.Perm()), ModTime: e.ModTime})
			return tw, err
		}
		finish = func() error {
			if err := tw.Close(); err != nil {
				return err
			}
			return closeCompression()
		}
	default:
		return fmt.Errorf("unknown archive format %d", format)
	}

	for i, name := range names {
		if err := p.add(p.src.Join(srcDir, name), name, entries[i]); err != nil {
			return err
		}
	}
	if err := finish(); err != nil {
		return fmt.Errorf("finish archive: %w", err)
	}
	return nil
}

func (p *packer) add(full, rel string, e vfs.Entry) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if p.isArchive(full) {
		return nil
	}
	p.prog.Name = full
	if e.IsDir && e.IsSymlink {
		p.res.Skipped = append(p.res.Skipped, full)
		return nil
	}
	if e.IsDir {
		if err := p.addDir(rel, e); err != nil {
			return fmt.Errorf("add %q: %w", rel, err)
		}
		children, err := p.src.List(full)
		if err != nil {
			return fmt.Errorf("list %q: %w", full, err)
		}
		sort.Slice(children, func(a, b int) bool { return children[a].Name < children[b].Name })
		for _, c := range children {
			if err := p.add(p.src.Join(full, c.Name), rel+"/"+c.Name, c); err != nil {
				return err
			}
		}
		return nil
	}

	in, err := p.src.Open(full)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := p.addFile(rel, e)
	if err != nil {
		return fmt.Errorf("add %q: %w", rel, err)
	}
	p.prog.FileDone, p.prog.FileSize = 0, e.Size
	n, err := p.copy(out, in)
	if err != nil {
		return err
	}
	if n != e.Size {
		// A tar header states the size in advance; the file must not change.
		return fmt.Errorf("%q changed while it was packed (%d bytes expected, %d read)", full, e.Size, n)
	}
	p.prog.FilesDone++
	p.emit()
	return nil
}

// Unpack extracts the archive at archivePath into the directory dstDir, which
// is created when it is missing. Entries with unsafe paths (absolute or with
// "..") and entries that are not plain files or directories, such as links,
// are not extracted and are reported in Result.Skipped.
func Unpack(ctx context.Context, src vfs.FS, archivePath string, dst vfs.FS, dstDir string, opts vfs.Options) (vfs.Result, error) {
	w := &worker{ctx: ctx, opts: opts}
	format, ok := Detect(archivePath)
	if !ok {
		return w.res, fmt.Errorf("%q is not a supported archive", archivePath)
	}
	e, err := src.Stat(archivePath)
	if err != nil {
		return w.res, fmt.Errorf("archive %q: %w", archivePath, err)
	}
	if err := vfs.MkdirAll(dst, dstDir, 0o755); err != nil {
		return w.res, err
	}
	x := &extractor{worker: w, dst: dst, dir: dstDir}
	switch {
	case format == Zip:
		return w.res, x.unzip(src, archivePath, e)
	case format.tarFamily():
		return w.res, x.untar(src, archivePath, e, format)
	}
	return w.res, x.unpackMounted(src, archivePath)
}

// unpackMounted extracts a format that is read through the archive file
// system (7z, rar, iso, rpm). Entries that FS hides (links, unsafe names)
// are not extracted.
func (x *extractor) unpackMounted(src vfs.FS, archivePath string) error {
	afs, err := Mount(x.ctx, src, archivePath, vfs.Options{})
	if err != nil {
		return err
	}
	defer afs.Close()
	type item struct {
		path string
		e    vfs.Entry
	}
	var items []item
	var walk func(dir string) error
	walk = func(dir string) error {
		list, err := afs.List(dir)
		if err != nil {
			return err
		}
		for _, e := range list {
			p := afs.Join(dir, e.Name)
			items = append(items, item{p, e})
			x.prog.BytesTotal += e.Size
			if e.IsDir {
				if err := walk(p); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk("/"); err != nil {
		return err
	}
	for _, it := range items {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimPrefix(it.path, "/")
		full, ok := x.target(name)
		if !ok {
			x.res.Skipped = append(x.res.Skipped, name)
			continue
		}
		if it.e.IsDir {
			if err := x.makeDir(full, it.e.Mode); err != nil {
				return err
			}
			continue
		}
		in, err := afs.Open(it.path)
		if err != nil {
			return err
		}
		err = x.makeFile(name, full, it.e.Mode, it.e.Size, in)
		_ = in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

type extractor struct {
	*worker
	dst vfs.FS
	dir string
}

// target maps an archive entry name to a path below the target directory. The
// result is empty when the name is unsafe.
func (x *extractor) target(name string) (string, bool) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "./")
	if name == "" || name == "." || strings.HasPrefix(name, "/") {
		return "", false
	}
	parts := strings.Split(strings.TrimSuffix(name, "/"), "/")
	for _, part := range parts {
		if part == ".." || part == "" || strings.ContainsRune(part, 0) {
			return "", false
		}
	}
	return x.dst.Join(append([]string{x.dir}, parts...)...), true
}

func (x *extractor) makeDir(full string, mode fs.FileMode) error {
	return vfs.MkdirAll(x.dst, full, mode.Perm()|0o700)
}

// makeFile writes one regular file from r.
func (x *extractor) makeFile(name, full string, mode fs.FileMode, size int64, r io.Reader) error {
	x.prog.Name = name
	if err := x.makeDir(x.dst.Parent(full), 0o755); err != nil {
		return err
	}
	existing, err := x.dst.Stat(full)
	switch {
	case err == nil:
		if existing.IsDir {
			return fmt.Errorf("target %q exists and is a directory", full)
		}
		overwrite, derr := x.decide(vfs.Entry{Name: name, Size: size}, existing, full)
		if derr != nil {
			return derr
		}
		if !overwrite {
			// The data still has to be read to get to the next entry.
			_, cerr := io.Copy(io.Discard, r)
			x.prog.FilesDone++
			x.emit()
			return cerr
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("check %q: %w", full, err)
	}

	out, err := x.dst.Create(full, mode.Perm()|0o600)
	if err != nil {
		return err
	}
	x.prog.FileDone, x.prog.FileSize = 0, size
	_, copyErr := x.copy(out, r)
	closeErr := out.Close()
	if copyErr == nil && closeErr != nil {
		copyErr = fmt.Errorf("close %q: %w", full, closeErr)
	}
	if copyErr != nil {
		if rmErr := x.dst.Remove(full); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return fmt.Errorf("%w (and removing the partial file failed: %v)", copyErr, rmErr)
		}
		return copyErr
	}
	x.prog.FilesDone++
	x.emit()
	return nil
}

// countingReader reports how much of the archive itself was read.
type countingReader struct {
	r    io.Reader
	done *int64
}

func (c countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	*c.done += int64(n)
	return n, err
}

func (x *extractor) untar(src vfs.FS, archivePath string, e vfs.Entry, format Format) error {
	f, err := src.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	// Progress follows the bytes read from the archive file, as the number of
	// entries is not known before the end of a tar stream.
	x.prog.BytesTotal = e.Size
	var read int64
	var r io.Reader = countingReader{r: f, done: &read}
	stream, release, err := tarStream(format, r)
	if err != nil {
		return fmt.Errorf("read %q: %w", archivePath, err)
	}
	defer release()
	tr := tar.NewReader(stream)
	for {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read %q: %w", archivePath, err)
		}
		full, ok := x.target(h.Name)
		switch {
		case !ok:
			if h.Name != "./" && h.Name != "." {
				x.res.Skipped = append(x.res.Skipped, h.Name)
			}
		case h.Typeflag == tar.TypeDir:
			if err := x.makeDir(full, fs.FileMode(h.Mode)); err != nil {
				return err
			}
		case h.Typeflag == tar.TypeReg:
			if err := x.makeFileTar(h.Name, full, fs.FileMode(h.Mode), h.Size, tr, &read); err != nil {
				return err
			}
		default:
			x.res.Skipped = append(x.res.Skipped, h.Name)
		}
		x.prog.BytesDone = read
		x.prog.Name = h.Name
		x.emit()
	}
}

// makeFileTar is makeFile for a tar entry: its progress is the position in the
// archive file, not the bytes written.
func (x *extractor) makeFileTar(name, full string, mode fs.FileMode, size int64, r io.Reader, read *int64) error {
	saved := x.opts.OnProgress
	x.opts.OnProgress = func(p vfs.Progress) {
		p.BytesDone = *read
		if saved != nil {
			saved(p)
		}
	}
	defer func() { x.opts.OnProgress = saved }()
	return x.makeFile(name, full, mode, size, r)
}

func (x *extractor) unzip(src vfs.FS, archivePath string, e vfs.Entry) error {
	f, err := src.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()
	ra, ok := f.(io.ReaderAt)
	size := e.Size
	if !ok {
		// A zip file is read from its end, which needs random access; copy
		// it to a temporary file when the file system cannot do that.
		tmp, err := os.CreateTemp("", "gcom-*.zip")
		if err != nil {
			return fmt.Errorf("create temporary file: %w", err)
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		x.prog.Name = archivePath
		n, err := x.copy(tmp, f)
		if err != nil {
			return err
		}
		ra, size = tmp, n
		x.prog = vfs.Progress{}
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return fmt.Errorf("read %q: %w", archivePath, err)
	}
	for _, zf := range zr.File {
		if !zf.FileInfo().IsDir() && zf.Mode().IsRegular() {
			x.prog.FilesTotal++
			x.prog.BytesTotal += int64(zf.UncompressedSize64)
		}
	}
	for _, zf := range zr.File {
		if err := x.ctx.Err(); err != nil {
			return err
		}
		full, ok := x.target(zf.Name)
		mode := zf.Mode()
		switch {
		case !ok:
			x.res.Skipped = append(x.res.Skipped, zf.Name)
		case mode.IsDir():
			if err := x.makeDir(full, mode); err != nil {
				return err
			}
		case mode.IsRegular():
			rc, err := zf.Open()
			if err != nil {
				return fmt.Errorf("read %q: %w", zf.Name, err)
			}
			err = x.makeFile(zf.Name, full, mode, int64(zf.UncompressedSize64), rc)
			_ = rc.Close()
			if err != nil {
				return err
			}
		default:
			x.res.Skipped = append(x.res.Skipped, zf.Name)
		}
	}
	return nil
}
