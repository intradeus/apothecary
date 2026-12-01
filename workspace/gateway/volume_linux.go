//go:build linux

package main

import "syscall"

// volumeBytes is the size of the filesystem holding path; 0 when it cannot
// be read.
func volumeBytes(path string) int64 {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0
	}
	return int64(s.Blocks) * int64(s.Bsize)
}

// freeBytes is what the filesystem holding path has free for an
// unprivileged writer; 0 when it cannot be read.
func freeBytes(path string) int64 {
	var s syscall.Statfs_t
	if err := syscall.Statfs(path, &s); err != nil {
		return 0
	}
	return int64(s.Bavail) * int64(s.Bsize)
}
