//go:build !linux

package main

import "os"

// statVolume is unknown off Linux, where no sandbox runs.
func statVolume(string) (int64, int64) { return 0, 0 }

// openNoFollow is Linux's: off it, a plain open.
func openNoFollow(path string) (*os.File, error) { return os.Open(path) }
