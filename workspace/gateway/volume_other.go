//go:build !linux

package main

// volumeBytes is unknown off Linux, where the gateway never runs: the build
// cache then has no cap.
func volumeBytes(string) int64 { return 0 }

// freeBytes is unknown off Linux.
func freeBytes(string) int64 { return 0 }
