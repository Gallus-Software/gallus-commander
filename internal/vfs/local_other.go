//go:build !unix

package vfs

import "os"

// ownerOf: systems without numeric owners report none.
func ownerOf(os.FileInfo) (uid, gid int, ok bool) { return 0, 0, false }
