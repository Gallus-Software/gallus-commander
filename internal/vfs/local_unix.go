//go:build unix

package vfs

import (
	"os"
	"syscall"
)

// ownerOf reads the numeric owner and group of a file.
func ownerOf(info os.FileInfo) (uid, gid int, ok bool) {
	if st, isStat := info.Sys().(*syscall.Stat_t); isStat {
		return int(st.Uid), int(st.Gid), true
	}
	return 0, 0, false
}
