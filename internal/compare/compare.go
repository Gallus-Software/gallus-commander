// Package compare finds the differences between two directory listings.
package compare

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"guisan/internal/vfs"
)

// Tolerance is how much two modification times may differ and still count as
// equal. Some file systems and servers store times with a coarse resolution.
const Tolerance = 2 * time.Second

// Result names the entries to mark in each of the two directories so that
// copying the marked entries over makes both sides alike: entries that exist
// on one side only, and for files on both sides the newer one. Files with
// different sizes but the same time are marked on both sides, because nobody
// can tell which one is right. A directory facing a file is marked on both
// sides. Directories on both sides are not looked into.
type Result struct {
	Left, Right []string
}

// Method says how files with the same name are compared, as in Midnight
// Commander.
type Method int

const (
	// Quick compares size and modification time.
	Quick Method = iota
	// SizeOnly compares the sizes only.
	SizeOnly
	// Thorough compares the content byte by byte (when the sizes are equal).
	Thorough
)

// Dirs compares two listings by name, size and modification time (Quick).
func Dirs(left, right []vfs.Entry) Result {
	res, _ := Compare(left, right, Quick, nil)
	return res
}

// Compare compares two listings. same reports whether the files of that name
// have equal content; it is only called for Thorough, for files of equal
// size. An error from same stops the comparison.
func Compare(left, right []vfs.Entry, method Method, same func(name string) (bool, error)) (Result, error) {
	byName := func(list []vfs.Entry) map[string]vfs.Entry {
		m := make(map[string]vfs.Entry, len(list))
		for _, e := range list {
			m[e.Name] = e
		}
		return m
	}
	l, r := byName(left), byName(right)
	var res Result
	both := func(name string) {
		res.Left = append(res.Left, name)
		res.Right = append(res.Right, name)
	}
	// byTime marks the newer file, or both when the times are alike.
	byTime := func(e, o vfs.Entry) {
		d := e.ModTime.Sub(o.ModTime)
		switch {
		case d > Tolerance:
			res.Left = append(res.Left, e.Name)
		case d < -Tolerance:
			res.Right = append(res.Right, e.Name)
		default:
			both(e.Name)
		}
	}
	for _, e := range left {
		o, ok := r[e.Name]
		switch {
		case !ok:
			res.Left = append(res.Left, e.Name)
		case e.IsDir != o.IsDir:
			both(e.Name)
		case e.IsDir:
			// the same directory on both sides
		case method == SizeOnly:
			if e.Size != o.Size {
				both(e.Name)
			}
		case method == Thorough:
			if e.Size != o.Size {
				byTime(e, o)
				continue
			}
			if same == nil {
				return Result{}, errors.New("compare: no content comparison given")
			}
			eq, err := same(e.Name)
			if err != nil {
				return Result{}, fmt.Errorf("compare %q: %w", e.Name, err)
			}
			if !eq {
				byTime(e, o)
			}
		default:
			d := e.ModTime.Sub(o.ModTime)
			switch {
			case d > Tolerance:
				res.Left = append(res.Left, e.Name)
			case d < -Tolerance:
				res.Right = append(res.Right, e.Name)
			case e.Size != o.Size:
				both(e.Name)
			}
		}
	}
	for _, e := range right {
		if _, ok := l[e.Name]; !ok {
			res.Right = append(res.Right, e.Name)
		}
	}
	return res, nil
}

// Equal reports whether two streams hold the same bytes. It stops early when
// ctx is cancelled.
func Equal(ctx context.Context, a, b io.Reader) (bool, error) {
	const size = 64 << 10
	ba, bb := make([]byte, size), make([]byte, size)
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		na, ea := io.ReadFull(a, ba)
		nb, eb := io.ReadFull(b, bb)
		if na != nb || !bytes.Equal(ba[:na], bb[:nb]) {
			return false, nil
		}
		endA := ea == io.EOF || ea == io.ErrUnexpectedEOF
		endB := eb == io.EOF || eb == io.ErrUnexpectedEOF
		if ea != nil && !endA {
			return false, fmt.Errorf("read: %w", ea)
		}
		if eb != nil && !endB {
			return false, fmt.Errorf("read: %w", eb)
		}
		if endA || endB {
			return endA == endB, nil
		}
	}
}
