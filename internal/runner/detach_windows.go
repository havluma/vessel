//go:build windows

package runner

import (
	"os/exec"
	"syscall"
)

// detach makes c live on after its starter: no window, a process group of its own.
func detach(c *exec.Cmd) {
	const createNoWindow, createNewProcessGroup = 0x08000000, 0x00000200
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup, HideWindow: true}
}
