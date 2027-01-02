package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/havluma/oar"
)

// sharedMemory are the files of a vessel's folder a shared-memory turn commits; never run/,
// its conversation, drop/ or keys.
var sharedMemory = []string{"memory.md", "journal", "skills", "SELF.md", "ANCHORS.md", "WORDS.md", "notes/score.md"}

// memoryGit runs git in dir, a minute at most, never asking for a password.
func memoryGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	c.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := c.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// memoryLog says one line of a failed step; the turn goes on.
func (a *app) memoryLog(what string, err error, out string) {
	line, _, _ := strings.Cut(out, "\n")
	fmt.Fprintf(a.errOut, "%s shared memory: %s failed: %v %s\n", time.Now().Format("15:04:05"), what, err, line)
}

// memoryShared is whether dir is a git repo with a remote.
func memoryShared(dir string) bool {
	out, err := memoryGit(dir, "remote")
	return err == nil && out != ""
}

// memoryPull pulls the shared memory of dir; a failed pull is said, and the work goes on.
func (a *app) memoryPull(dir string) error {
	out, err := memoryGit(dir, "pull", "--rebase", "--autostash")
	if err != nil {
		a.memoryLog("pull", err, out)
	}
	return err
}

// memoryBefore pulls the shared memory; false: dir is no git repo with a remote.
func (a *app) memoryBefore(dir string) bool {
	if !memoryShared(dir) {
		return false
	}
	_ = a.memoryPull(dir)
	return true
}

// memoryTurn is memoryBefore for a turn that begins: a turn the person's own words started does not
// wait for the pull (the one after the turn brings the news), any other does, and run/trace.jsonl says how long.
func (a *app) memoryTurn(dir string) bool {
	if !memoryShared(dir) {
		return false
	}
	if a.byPerson {
		return true
	}
	t0 := time.Now()
	err := a.memoryPull(dir)
	t := oar.Trace{Ev: "pull", Took: max(time.Since(t0), 1)}
	if err != nil {
		t.Err = err.Error()
	}
	tr, done := traceFile(dir)
	tr(t)
	done()
	return true
}

// memoryAfter commits the memory files a turn changed and pushes them (pulling first).
func (a *app) memoryAfter(dir string) {
	var paths []string
	for _, p := range sharedMemory {
		if _, err := os.Stat(filepath.Join(dir, p)); err == nil {
			paths = append(paths, p)
		}
	}
	if len(paths) > 0 {
		memoryGit(dir, append([]string{"add", "-A", "--"}, paths...)...)
		if _, err := memoryGit(dir, append([]string{"diff", "--cached", "--quiet", "--"}, paths...)...); err != nil {
			host, _ := os.Hostname()
			msg := []string{"commit", "-q", "-m", fmt.Sprintf("turn %s on %s", time.Now().Format("20060102-150405"), host), "--"}
			if out, err := memoryGit(dir, append(msg, paths...)...); err != nil {
				a.memoryLog("commit", err, out)
			}
		}
	}
	for _, step := range [][]string{{"pull", "--rebase", "--autostash"}, {"push", "-q"}} {
		if out, err := memoryGit(dir, step...); err != nil {
			a.memoryLog(step[0], err, out)
			return
		}
	}
}
