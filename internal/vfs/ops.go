package vfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
)

// ErrCancelled is returned when the user aborts an operation.
var ErrCancelled = context.Canceled

// Item is one source with its explicit destination path.
type Item struct {
	Src string
	Dst string
}

// Decision is the answer to an overwrite question.
type Decision int

// Possible answers to an overwrite question.
const (
	Overwrite Decision = iota
	Skip
	OverwriteAll
	SkipAll
	Cancel
)

// Progress describes how far an operation has come.
type Progress struct {
	Name       string // path of the entry being processed
	FileDone   int64  // bytes of the current file
	FileSize   int64  // size of the current file
	BytesDone  int64
	BytesTotal int64
	FilesDone  int
	FilesTotal int
}

// Options configures Copy, Move and Delete.
type Options struct {
	// OnProgress is called from the worker goroutine after each chunk.
	OnProgress func(Progress)
	// Resolve is asked what to do when dst already exists. It may block. A
	// nil Resolve overwrites without asking.
	Resolve func(src, existing Entry, dstPath string) Decision
}

// Result reports what an operation did not do.
type Result struct {
	// Skipped lists symbolic links to directories that were not followed.
	Skipped []string
}

const bufferSize = 256 * 1024

type job struct {
	ctx  context.Context
	src  FS
	dst  FS
	opts Options
	move bool

	prog      Progress
	policy    Decision
	hasPolicy bool
	res       Result
}

func newJob(ctx context.Context, src, dst FS, opts Options, move bool) *job {
	return &job{ctx: ctx, src: src, dst: dst, opts: opts, move: move}
}

// Copy copies the items from src to dst. Directories are copied recursively.
func Copy(ctx context.Context, src, dst FS, items []Item, opts Options) (Result, error) {
	j := newJob(ctx, src, dst, opts, false)
	entries, err := j.prepare(items, true)
	if err != nil {
		return j.res, err
	}
	for i, it := range items {
		if err := j.copyTree(it.Src, it.Dst, entries[i], true); err != nil {
			return j.res, err
		}
	}
	return j.res, nil
}

// Move moves the items from src to dst. Inside one file system it renames;
// otherwise, or when renaming is impossible, it copies and then removes each
// source file after it was copied successfully.
func Move(ctx context.Context, src, dst FS, items []Item, opts Options) (Result, error) {
	j := newJob(ctx, src, dst, opts, true)
	sameFS := src.ID() == dst.ID()
	var entries []Entry
	var err error
	if sameFS {
		entries, err = j.prepare(items, false)
		j.prog.FilesTotal = len(items)
	} else {
		entries, err = j.prepare(items, true)
	}
	if err != nil {
		return j.res, err
	}
	for i, it := range items {
		if err := j.ctx.Err(); err != nil {
			return j.res, err
		}
		e := entries[i]
		j.prog.Name = it.Src
		if sameFS {
			if _, serr := dst.Stat(it.Dst); serr != nil {
				if !errors.Is(serr, fs.ErrNotExist) {
					return j.res, fmt.Errorf("check %q: %w", it.Dst, serr)
				}
				if rerr := dst.Rename(it.Src, it.Dst); rerr == nil {
					j.prog.FilesDone++
					j.emit()
					continue
				}
				// Renaming failed (for example across devices): copy instead.
			}
			// The item is counted again by the scan below.
			j.prog.FilesTotal--
			if err := j.scan(it.Src, e, true); err != nil {
				return j.res, err
			}
		}
		if err := j.copyTree(it.Src, it.Dst, e, true); err != nil {
			return j.res, err
		}
	}
	return j.res, nil
}

// Delete removes the paths recursively. Symbolic links are removed, never
// followed.
func Delete(ctx context.Context, fsys FS, paths []string, opts Options) error {
	j := newJob(ctx, fsys, nil, opts, false)
	entries := make([]Entry, len(paths))
	for i, p := range paths {
		e, err := fsys.Stat(p)
		if err != nil {
			return fmt.Errorf("delete %q: %w", p, err)
		}
		entries[i] = e
		if err := j.countDelete(p, e); err != nil {
			return err
		}
	}
	for i, p := range paths {
		if err := j.removeTree(p, entries[i]); err != nil {
			return err
		}
	}
	return nil
}

// MkdirAll creates a directory and all missing parents.
func MkdirAll(fsys FS, path string, perm fs.FileMode) error {
	e, err := fsys.Stat(path)
	if err == nil {
		if !e.IsDir {
			return fmt.Errorf("create directory %q: exists and is not a directory", path)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check %q: %w", path, err)
	}
	if parent := fsys.Parent(path); parent != path {
		if err := MkdirAll(fsys, parent, perm); err != nil {
			return err
		}
	}
	return fsys.Mkdir(path, perm)
}

// prepare stats all sources, rejects impossible requests and optionally
// computes the totals for the progress display.
func (j *job) prepare(items []Item, withScan bool) ([]Entry, error) {
	entries := make([]Entry, len(items))
	for i, it := range items {
		if err := j.checkNotInto(it); err != nil {
			return nil, err
		}
		e, err := j.src.Stat(it.Src)
		if err != nil {
			return nil, fmt.Errorf("source %q: %w", it.Src, err)
		}
		entries[i] = e
		if withScan {
			if err := j.scan(it.Src, e, true); err != nil {
				return nil, err
			}
		}
	}
	return entries, nil
}

// ErrIntoItself is returned when a directory would be copied into itself.
var ErrIntoItself = errors.New("cannot copy a directory into itself")

// ErrSameFile is returned when source and destination are the same path.
var ErrSameFile = errors.New("source and destination are the same")

func (j *job) checkNotInto(it Item) error {
	if j.src.ID() != j.dst.ID() {
		return nil
	}
	if j.src.Join(it.Src) == j.dst.Join(it.Dst) {
		return fmt.Errorf("%q: %w", it.Src, ErrSameFile)
	}
	srcClean := j.src.Join(it.Src)
	p := j.dst.Join(it.Dst)
	for {
		parent := j.dst.Parent(p)
		if parent == p {
			return nil
		}
		if parent == srcClean {
			return fmt.Errorf("%q into %q: %w", it.Src, it.Dst, ErrIntoItself)
		}
		p = parent
	}
}

// descend reports whether the entry is traversed as a directory. Symbolic
// links to directories are only followed when copying, and only at top level,
// so that links can never cause endless recursion or deletion of link targets.
func (j *job) descend(e Entry, top bool) bool {
	return e.IsDir && (!e.IsSymlink || (top && !j.move))
}

func (j *job) skipLink(e Entry, top bool) bool {
	return e.IsDir && e.IsSymlink && !j.descend(e, top)
}

func (j *job) scan(path string, e Entry, top bool) error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	if j.skipLink(e, top) {
		return nil
	}
	if !j.descend(e, top) {
		j.prog.FilesTotal++
		j.prog.BytesTotal += e.Size
		return nil
	}
	children, err := j.src.List(path)
	if err != nil {
		return fmt.Errorf("scan %q: %w", path, err)
	}
	for _, c := range children {
		if err := j.scan(j.src.Join(path, c.Name), c, false); err != nil {
			return err
		}
	}
	return nil
}

func (j *job) emit() {
	if j.opts.OnProgress != nil {
		j.opts.OnProgress(j.prog)
	}
}

func (j *job) copyTree(srcPath, dstPath string, e Entry, top bool) error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	j.prog.Name = srcPath
	if j.skipLink(e, top) {
		j.res.Skipped = append(j.res.Skipped, srcPath)
		return nil
	}
	if !j.descend(e, top) {
		return j.copyFile(srcPath, dstPath, e)
	}

	if err := j.ensureDir(dstPath, e); err != nil {
		return err
	}
	children, err := j.src.List(srcPath)
	if err != nil {
		return fmt.Errorf("list %q: %w", srcPath, err)
	}
	sort.Slice(children, func(a, b int) bool { return children[a].Name < children[b].Name })
	for _, c := range children {
		if err := j.copyTree(j.src.Join(srcPath, c.Name), j.dst.Join(dstPath, c.Name), c, false); err != nil {
			return err
		}
	}
	if j.move {
		return j.removeDirIfEmpty(srcPath)
	}
	return nil
}

func (j *job) ensureDir(dstPath string, e Entry) error {
	existing, err := j.dst.Stat(dstPath)
	if err == nil {
		if !existing.IsDir {
			return fmt.Errorf("target %q exists and is not a directory", dstPath)
		}
		return nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("check %q: %w", dstPath, err)
	}
	return j.dst.Mkdir(dstPath, e.Mode.Perm()|0o700)
}

func (j *job) removeDirIfEmpty(path string) error {
	rest, err := j.src.List(path)
	if err != nil {
		return fmt.Errorf("list %q: %w", path, err)
	}
	if len(rest) > 0 {
		// Some entries were skipped and stay in place.
		return nil
	}
	return j.src.Remove(path)
}

func (j *job) copyFile(srcPath, dstPath string, e Entry) error {
	existing, err := j.dst.Stat(dstPath)
	switch {
	case err == nil:
		if existing.IsDir {
			return fmt.Errorf("target %q exists and is a directory", dstPath)
		}
		d, derr := j.decide(e, existing, dstPath)
		if derr != nil {
			return derr
		}
		if d == Skip {
			j.prog.FilesDone++
			j.prog.BytesDone += e.Size
			j.emit()
			return nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("check %q: %w", dstPath, err)
	}

	j.prog.FileDone, j.prog.FileSize = 0, e.Size
	if err := j.transfer(srcPath, dstPath, e); err != nil {
		return err
	}
	j.prog.FilesDone++
	j.emit()
	if j.move {
		return j.src.Remove(srcPath)
	}
	return nil
}

func (j *job) decide(src, existing Entry, dstPath string) (Decision, error) {
	if j.hasPolicy {
		return j.policy, nil
	}
	if j.opts.Resolve == nil {
		return Overwrite, nil
	}
	switch d := j.opts.Resolve(src, existing, dstPath); d {
	case OverwriteAll:
		j.policy, j.hasPolicy = Overwrite, true
		return Overwrite, nil
	case SkipAll:
		j.policy, j.hasPolicy = Skip, true
		return Skip, nil
	case Cancel:
		return Cancel, ErrCancelled
	default:
		return d, nil
	}
}

// transfer streams one file. A partially written target is removed again.
func (j *job) transfer(srcPath, dstPath string, e Entry) error {
	in, err := j.src.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := j.dst.Create(dstPath, e.Mode.Perm()|0o600)
	if err != nil {
		return err
	}
	copyErr := j.stream(in, out, srcPath, dstPath)
	closeErr := out.Close()
	if copyErr == nil && closeErr != nil {
		copyErr = fmt.Errorf("close %q: %w", dstPath, closeErr)
	}
	if copyErr != nil {
		if rmErr := j.dst.Remove(dstPath); rmErr != nil && !errors.Is(rmErr, fs.ErrNotExist) {
			return fmt.Errorf("%w (and removing the partial file failed: %v)", copyErr, rmErr)
		}
		return copyErr
	}
	return nil
}

func (j *job) stream(in io.Reader, out io.Writer, srcPath, dstPath string) error {
	buf := make([]byte, bufferSize)
	for {
		if err := j.ctx.Err(); err != nil {
			return err
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return fmt.Errorf("write %q: %w", dstPath, werr)
			}
			j.prog.FileDone += int64(n)
			j.prog.BytesDone += int64(n)
			j.emit()
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return fmt.Errorf("read %q: %w", srcPath, rerr)
		}
	}
}

func (j *job) countDelete(path string, e Entry) error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	if !e.IsDir || e.IsSymlink {
		j.prog.FilesTotal++
		return nil
	}
	children, err := j.src.List(path)
	if err != nil {
		return fmt.Errorf("scan %q: %w", path, err)
	}
	for _, c := range children {
		if err := j.countDelete(j.src.Join(path, c.Name), c); err != nil {
			return err
		}
	}
	j.prog.FilesTotal++
	return nil
}

func (j *job) removeTree(path string, e Entry) error {
	if err := j.ctx.Err(); err != nil {
		return err
	}
	j.prog.Name = path
	if e.IsDir && !e.IsSymlink {
		children, err := j.src.List(path)
		if err != nil {
			return fmt.Errorf("list %q: %w", path, err)
		}
		for _, c := range children {
			if err := j.removeTree(j.src.Join(path, c.Name), c); err != nil {
				return err
			}
		}
	}
	if err := j.src.Remove(path); err != nil {
		return err
	}
	j.prog.FilesDone++
	j.emit()
	return nil
}
