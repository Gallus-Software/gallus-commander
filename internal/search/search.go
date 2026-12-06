// Package search finds files by name and by content on any vfs.FS.
package search

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"guisan/internal/vfs"
)

// Options say what to look for.
type Options struct {
	// Name is a list of name patterns separated by ";". A pattern with * or ?
	// must match the whole name; any other pattern matches when the name
	// contains it. Names are compared without regard to case. Empty matches
	// every name.
	Name string
	// Text is searched in the content of files; empty means no content search.
	Text string
	// CaseSensitive applies to Text only.
	CaseSensitive bool
	// MaxFileSize is the largest file whose content is searched; 0 means 16 MB.
	MaxFileSize int64
	// MaxResults ends the search after that many hits; 0 means 5000.
	MaxResults int

	// Regex makes Name and Text regular expressions (Go syntax) instead of
	// shell patterns and plain text. A name expression matches anywhere in
	// the name.
	Regex bool
	// NameCase makes the name comparison case sensitive.
	NameCase bool
	// NotContaining turns the content search around: files that do not hold
	// Text are hits.
	NotContaining bool
	// NoRecursive searches the start directory only.
	NoRecursive bool
	// SkipHidden ignores names that start with a dot, and does not enter
	// such directories.
	SkipHidden bool
	// FollowLinks enters symbolic links to directories (to a depth of 64).
	FollowLinks bool
	// MinSize and MaxSize limit the size of the files found; 0 means no limit.
	// Directories are never hits when a size limit is set.
	MinSize, MaxSize int64
}

// Result is one hit.
type Result struct {
	Dir   string
	Entry vfs.Entry
}

// Stats summarise a finished search.
type Stats struct {
	Found int
	// Skipped counts directories and files that could not be read.
	Skipped int
	// Truncated is set when the search stopped at MaxResults.
	Truncated bool
}

const (
	defaultMaxFileSize = 16 << 20
	defaultMaxResults  = 5000
	binaryProbe        = 8192
)

// Run walks root and its subdirectories and calls found for every hit, in the
// order of the walk. It does not follow symbolic links to directories. An
// unreadable directory or file is counted and skipped. Run returns the
// context's error when cancelled. found is called from the calling goroutine.
func Run(ctx context.Context, fsys vfs.FS, root string, opt Options, found func(Result)) (Stats, error) {
	if opt.MaxFileSize <= 0 {
		opt.MaxFileSize = defaultMaxFileSize
	}
	if opt.MaxResults <= 0 {
		opt.MaxResults = defaultMaxResults
	}
	w := &walker{fsys: fsys, opt: opt, found: found}
	if opt.Regex {
		var err error
		if strings.TrimSpace(opt.Name) != "" {
			if w.nameRE, err = compileRegex(opt.Name, opt.NameCase, false); err != nil {
				return Stats{}, fmt.Errorf("name pattern: %w", err)
			}
		}
		if opt.Text != "" {
			if w.textRE, err = compileRegex(opt.Text, opt.CaseSensitive, true); err != nil {
				return Stats{}, fmt.Errorf("text pattern: %w", err)
			}
			w.hasText = true
		}
	} else {
		w.names = splitPatterns(opt.Name, opt.NameCase)
		if opt.Text != "" && !opt.CaseSensitive {
			w.needle = bytes.ToLower([]byte(opt.Text))
		} else {
			w.needle = []byte(opt.Text)
		}
		w.hasText = len(w.needle) > 0
	}
	err := w.walk(ctx, root, 0)
	if errors.Is(err, errEnough) {
		err = nil
	}
	return w.stats, err
}

var errEnough = errors.New("enough results")

type walker struct {
	fsys   vfs.FS
	opt    Options
	found  func(Result)
	names  []string
	needle []byte
	nameRE *regexp.Regexp
	textRE *regexp.Regexp
	// hasText is set when the content is searched.
	hasText bool
	stats   Stats
}

// compileRegex compiles expr; multiline makes ^ and $ match at every line.
func compileRegex(expr string, caseSensitive, multiline bool) (*regexp.Regexp, error) {
	flags := ""
	if !caseSensitive {
		flags += "i"
	}
	if multiline {
		flags += "m"
	}
	if flags != "" {
		expr = "(?" + flags + ")" + expr
	}
	return regexp.Compile(expr)
}

// maxDepth stops runaway recursion through symbolic links.
const maxDepth = 64

func (w *walker) walk(ctx context.Context, dir string, depth int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := w.fsys.List(dir)
	if err != nil {
		w.stats.Skipped++
		return nil
	}
	vfs.Sort(entries, vfs.SortName, false)
	sized := w.opt.MinSize > 0 || w.opt.MaxSize > 0
	var subdirs []vfs.Entry
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.opt.SkipHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if e.IsDir {
			if (!e.IsSymlink || w.opt.FollowLinks) && !w.opt.NoRecursive && depth < maxDepth {
				subdirs = append(subdirs, e)
			}
			// A directory is a hit by name when no content is searched.
			if !w.hasText && !sized && w.nameMatches(e.Name) {
				if err := w.hit(dir, e); err != nil {
					return err
				}
			}
			continue
		}
		if !w.nameMatches(e.Name) {
			continue
		}
		if (w.opt.MinSize > 0 && e.Size < w.opt.MinSize) || (w.opt.MaxSize > 0 && e.Size > w.opt.MaxSize) {
			continue
		}
		if w.hasText {
			ok, err := w.contains(ctx, w.fsys.Join(dir, e.Name), e)
			if err != nil {
				return err
			}
			if ok == w.opt.NotContaining {
				continue
			}
		}
		if err := w.hit(dir, e); err != nil {
			return err
		}
	}
	for _, e := range subdirs {
		if err := w.walk(ctx, w.fsys.Join(dir, e.Name), depth+1); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) hit(dir string, e vfs.Entry) error {
	w.stats.Found++
	w.found(Result{Dir: dir, Entry: e})
	if w.stats.Found >= w.opt.MaxResults {
		w.stats.Truncated = true
		return errEnough
	}
	return nil
}

func splitPatterns(s string, caseSensitive bool) []string {
	var out []string
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p != "" {
			if !caseSensitive {
				p = strings.ToLower(p)
			}
			out = append(out, p)
		}
	}
	return out
}

func (w *walker) nameMatches(name string) bool {
	if w.opt.Regex {
		return w.nameRE == nil || w.nameRE.MatchString(name)
	}
	if len(w.names) == 0 {
		return true
	}
	if !w.opt.NameCase {
		name = strings.ToLower(name)
	}
	for _, p := range w.names {
		if strings.ContainsAny(p, "*?[") {
			if ok, err := path.Match(p, name); err == nil && ok {
				return true
			}
		} else if strings.Contains(name, p) {
			return true
		}
	}
	return false
}

// contains reports whether the file holds the text. Binary files (a zero byte
// in the first 8 KiB), special files and files above the size limit never match.
func (w *walker) contains(ctx context.Context, p string, e vfs.Entry) (bool, error) {
	if !e.Mode.IsRegular() || e.Size > w.opt.MaxFileSize {
		return false, nil
	}
	r, err := w.fsys.Open(p)
	if err != nil {
		w.stats.Skipped++
		return false, nil
	}
	defer r.Close()

	if w.textRE != nil {
		data, err := io.ReadAll(io.LimitReader(r, w.opt.MaxFileSize+1))
		if err != nil {
			w.stats.Skipped++
			return false, nil
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if bytes.IndexByte(data[:min(len(data), binaryProbe)], 0) >= 0 {
			return false, nil
		}
		return w.textRE.Match(data), nil
	}

	const chunk = 64 << 10
	keep := len(w.needle) - 1
	buf := make([]byte, 0, chunk+keep)
	first := true
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		tmp := make([]byte, chunk)
		n, rerr := io.ReadFull(r, tmp)
		if n > 0 {
			part := tmp[:n]
			if first && bytes.IndexByte(part[:min(n, binaryProbe)], 0) >= 0 {
				return false, nil
			}
			first = false
			if !w.opt.CaseSensitive {
				part = bytes.ToLower(part)
			}
			buf = append(buf, part...)
			if bytes.Contains(buf, w.needle) {
				return true, nil
			}
			if len(buf) > keep {
				buf = append(buf[:0], buf[len(buf)-keep:]...)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
				return false, nil
			}
			w.stats.Skipped++
			return false, nil
		}
	}
}
