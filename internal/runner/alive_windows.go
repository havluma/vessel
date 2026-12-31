//go:build windows

package runner

import "syscall"

// alive reports whether the process pid runs.
func alive(pid int) bool {
	const queryLimited = 0x1000
	const stillActive = 259
	h, err := syscall.OpenProcess(queryLimited, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
