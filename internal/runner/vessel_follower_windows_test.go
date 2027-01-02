package runner

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// init lets a copy of the test binary stand in for ssh.exe (before its flags are read): it says its
// pid and stays.
func init() {
	if os.Getenv("FOLLOWER_ROLE") == "ssh" {
		_ = os.WriteFile(os.Getenv("FOLLOWER_PID"), []byte(strconv.Itoa(os.Getpid())), 0o644)
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

// TestFollowerHelper is not a test: TestFollowEndsWithProcess runs it as the process that follows.
func TestFollowerHelper(t *testing.T) {
	if os.Getenv("FOLLOWER_ROLE") != "live" {
		return
	}
	os.Setenv("FOLLOWER_ROLE", "ssh")
	go func() { _ = remote(context.Background(), "host", []string{"follow"}, nil, io.Discard) }()
	for end := time.Now().Add(20 * time.Second); !exists(os.Getenv("FOLLOWER_PID")) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	os.Exit(0) // as at a kill: nothing is cancelled or waited for
}

// The ssh of a follow ends with the process that follows, however that ends.
func TestFollowEndsWithProcess(t *testing.T) {
	bin := t.TempDir()
	b, err := os.ReadFile(must(os.Executable()))
	if err == nil {
		err = os.WriteFile(filepath.Join(bin, "ssh.exe"), b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(bin, "pid")
	c := exec.Command(must(os.Executable()), "-test.run=TestFollowerHelper")
	c.Env = append(os.Environ(), "FOLLOWER_ROLE=live", "FOLLOWER_PID="+pidFile, "PATH="+bin)
	if err := c.Run(); err != nil {
		t.Fatal(err)
	}
	s, _ := os.ReadFile(pidFile)
	pid, err := strconv.Atoi(string(s))
	if err != nil {
		t.Fatalf("no ssh ran: %q", s)
	}
	t.Cleanup(func() { // never leave it behind
		if p, err := os.FindProcess(pid); err == nil && pidAlive(uint32(pid)) {
			_ = p.Kill()
			_, _ = p.Wait()
		}
	})
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if !pidAlive(uint32(pid)) {
			return
		}
	}
	t.Errorf("ssh (pid %d) is alive 5 s after the process it followed for", pid)
}
