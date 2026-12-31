package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// Shared memory: two clones of one vessel each change memory.md, each runs a turn; the turns
// pull, commit and push, and both lines end up in both (union merge keeps both).
func TestSharedMemoryTurns(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	git := func(dir string, args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	bare, a, b := filepath.Join(root, "bare.git"), filepath.Join(root, "a"), filepath.Join(root, "b")
	git(root, "init", "-q", "--bare", "-b", "main", bare)
	git(root, "clone", "-q", bare, a)
	files := map[string]string{"vessel.toml": "[vessel]\nname = \"wick\"\npurpose = \"keep a light\"\n\n[memory]\nshared = true\n",
		".gitattributes": "memory.md merge=union\njournal/** merge=union\n", "memory.md": "# memory\n", ".gitignore": "run/\n"}
	for n, s := range files {
		if err := os.WriteFile(filepath.Join(a, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{a, b} {
		if d == b {
			git(root, "clone", "-q", bare, b)
		}
		git(d, "config", "user.name", "t")
		git(d, "config", "user.email", "t@t")
		git(d, "config", "core.autocrlf", "false")
		if d == a {
			git(a, "checkout", "-q", "-b", "main")
			git(a, "add", "-A")
			git(a, "commit", "-q", "-m", "base")
			git(a, "push", "-q", "-u", "origin", "main")
		}
	}
	turn := func(dir, line string) {
		t.Helper()
		if line != "" {
			f, _ := os.OpenFile(filepath.Join(dir, "memory.md"), os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString(line + "\n")
			f.Close()
		}
		folder := filepath.Join(dir, "run", "turn")
		if err := vessel.WriteTurn(folder, vessel.Turn{Prompt: "hello", Dir: dir}); err != nil {
			t.Fatal(err)
		}
		ta := newApp(t, "")
		ta.login(t)
		ta.client = &fakeModel{steps: []oar.Response{says("ok")}}
		if code := ta.main(context.Background(), []string{"run", "--turn", folder, dir}); code != 0 {
			t.Fatalf("%d %s", code, ta.err.String())
		}
	}
	turn(a, "from a")
	turn(b, "from b")
	turn(a, "")
	for _, d := range []string{a, b} {
		m, _ := os.ReadFile(filepath.Join(d, "memory.md"))
		if !strings.Contains(string(m), "from a") || !strings.Contains(string(m), "from b") || strings.Contains(string(m), "<<<") {
			t.Errorf("%s: %q", d, m)
		}
	}
}
