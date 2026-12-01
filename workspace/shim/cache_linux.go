//go:build linux

package main

import (
	"os"
	"syscall"
)

// statVolume is the size and free bytes of the volume holding path; 0, 0
// when it cannot be read.
func statVolume(path string) (total, free int64) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0, 0
	}
	return int64(s.Blocks) * int64(s.Bsize), int64(s.Bavail) * int64(s.Bsize)
}

// openNoFollow opens path for reading, refusing a final link.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}
