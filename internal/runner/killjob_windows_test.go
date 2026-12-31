package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// TestKillTreeHelper is not a test: the test binary re-executed by TestKillTreeOnExit is a
// "parent" (kills its tree on exit, starts a grandchild, records its pid, exits) or a "sleeper".
func TestKillTreeHelper(t *testing.T) {
	switch os.Getenv("KILLJOB_ROLE") {
	case "parent":
		if err := killTreeOnExit(); err != nil {
			os.Exit(3)
		}
		c := exec.Command(os.Args[0], "-test.run=TestKillTreeHelper")
		c.Env = append(os.Environ(), "KILLJOB_ROLE=sleeper")
		if err := c.Start(); err != nil {
			os.Exit(4)
		}
		if err := os.WriteFile(os.Getenv("KILLJOB_PIDFILE"), []byte(strconv.Itoa(c.Process.Pid)), 0o644); err != nil {
			os.Exit(5)
		}
		os.Exit(0) // the grandchild is still running
	case "sleeper":
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
}

func pidAlive(pid uint32) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func TestKillTreeOnExit(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	c := exec.Command(os.Args[0], "-test.run=TestKillTreeHelper")
	c.Env = append(os.Environ(), "KILLJOB_ROLE=parent", "KILLJOB_PIDFILE="+pidFile)
	if err := c.Run(); err != nil {
		t.Fatalf("parent: %v", err)
	}
	b, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("no grandchild pid: %v", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatalf("pid %q: %v", b, err)
	}
	pid := uint32(n)
	t.Cleanup(func() { // never leave it behind
		if p, err := os.FindProcess(int(pid)); err == nil && pidAlive(pid) {
			p.Kill()
		}
	})
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !pidAlive(pid) {
			return
		}
	}
	t.Fatalf("grandchild %d is still alive 5s after its parent ended", pid)
}
