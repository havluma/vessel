//go:build windows

package runner

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile waits until f is this process's alone; the system lets go when f closes or the process
// ends. It locks one byte far past the end: Windows refuses reads and writes of a locked range.
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &windows.Overlapped{OffsetHigh: 1 << 30})
}
