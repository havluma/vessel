//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
)

// detach makes c live on after its starter: a session of its own.
func detach(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
