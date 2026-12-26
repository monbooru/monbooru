//go:build !windows

package fsx

import (
	"errors"
	"os"
	"syscall"
)

// IsCrossDevice reports whether a rename failed because it crossed filesystems.
func IsCrossDevice(err error) bool { return errors.Is(err, syscall.EXDEV) }

func rename(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }
