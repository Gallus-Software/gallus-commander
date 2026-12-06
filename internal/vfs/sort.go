package vfs

import (
	"path/filepath"
	"sort"
	"strings"
)

// SortKey selects the sort criterion of a listing.
type SortKey int

// Supported sort criteria.
const (
	SortName SortKey = iota
	SortExt
	SortSize
	SortTime
)

// Sort orders entries in place. Directories always come first. With desc set,
// the order inside the directory and the file group is reversed.
func Sort(entries []Entry, key SortKey, desc bool) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		c := compare(a, b, key)
		if desc {
			return c > 0
		}
		return c < 0
	})
}

func compare(a, b Entry, key SortKey) int {
	switch key {
	case SortExt:
		if c := strings.Compare(ext(a), ext(b)); c != 0 {
			return c
		}
	case SortSize:
		if a.Size != b.Size {
			if a.Size < b.Size {
				return -1
			}
			return 1
		}
	case SortTime:
		if !a.ModTime.Equal(b.ModTime) {
			if a.ModTime.Before(b.ModTime) {
				return -1
			}
			return 1
		}
	}
	return compareNames(a.Name, b.Name)
}

// compareNames compares case-insensitively first and falls back to an exact
// comparison so that the order is stable and deterministic.
func compareNames(a, b string) int {
	if c := strings.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func ext(e Entry) string {
	if e.IsDir {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(e.Name), "."))
}
