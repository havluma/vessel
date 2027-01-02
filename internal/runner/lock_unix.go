//go:build !windows

package runner

import (
	"os"
	"syscall"
)

// lockFile waits until f is this process's alone; the system lets go when f closes or the process ends.
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) }
