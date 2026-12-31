//go:build !windows

package runner

import "syscall"

// alive reports whether the process pid runs.
func alive(pid int) bool {
	return pid > 0 && (syscall.Kill(pid, 0) == nil || syscall.Kill(pid, 0) == syscall.EPERM)
}
