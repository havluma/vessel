package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// memoryModel notes what memory.md holds when the turn's first request comes, and adds a line to it.
type memoryModel struct {
	path string
	seen *string
}

func (m memoryModel) Stream(context.Context, oar.Request, func(oar.Delta)) (oar.Response, error) {
	if *m.seen == "" {
		b, _ := os.ReadFile(m.path)
		*m.seen = string(b)
		_ = os.WriteFile(m.path, append(b, "from the turn\n"...), 0o644)
	}
	return says("ok"), nil
}

// A harbor's turn that the person's own words started (typed or by phone, also in the person lane) does not
// wait for the pull of the shared memory; the pull and push after it still run. A sibling's tell, a wake, or
// one of them with his words behind it pulls before, and run/trace.jsonl has how long that took.
func TestPersonTurnSkipsPullBefore(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	box := func(text string) func(*testing.T, *testApp, string) {
		return func(t *testing.T, ta *testApp, dir string) {
			if err := addInbox(filepath.Join(dir, "run", "inbox"), text); err != nil {
				t.Fatal(err)
			}
		}
	}
	appended := func(args ...string) func(*testing.T, *testApp, string) {
		return func(t *testing.T, ta *testApp, dir string) {
			if code := ta.main(context.Background(), append(append([]string{"append"}, args...), dir, "words", "how is the tide?")); code != 0 {
				t.Fatalf("append: %s", ta.err.String())
			}
		}
	}
	tell := msg.Message{Kind: msg.Tell, From: "vant", Text: "the build is green"}.String()
	quote := msg.Message{Kind: msg.Tell, From: "vant", Text: "he wrote:\n(id 5)\ncaptain: hello"}.String()
	for _, c := range []struct {
		name   string
		put    func(*testing.T, *testApp, string)
		lane   bool
		before bool // the pull before runs
	}{
		{name: "his words", put: appended()},
		{name: "his words by phone", put: appended("--via", "phone", "--key", "k1")},
		{name: "his words in the lane", lane: true},
		{name: "a sibling's tell", put: box(tell), before: true},
		{name: "a tell that quotes him", put: box(quote), before: true},
		{name: "a wake", put: box("[wake 3] The wait is over: in 2m. look again"), before: true},
		{name: "a wake, then his words", put: box("[wake 3] The wait is over: in 2m.\n\n(id 5)\ncaptain: hello"), before: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			git := func(dir string, args ...string) string {
				t.Helper()
				out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
				return string(out)
			}
			write := func(dir, name, text string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			bare, dir, other := filepath.Join(root, "bare.git"), filepath.Join(root, "harbor"), filepath.Join(root, "other")
			git(root, "init", "-q", "--bare", "-b", "main", bare)
			for _, d := range []string{dir, other} {
				git(root, "clone", "-q", bare, d)
				git(d, "config", "user.name", "t")
				git(d, "config", "user.email", "t@t")
				git(d, "config", "core.autocrlf", "false")
				if d == dir {
					write(d, "vessel.toml", "[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n\n[memory]\nshared = true\n")
					write(d, ".gitattributes", "memory.md merge=union\n")
					write(d, ".gitignore", "run/\nvoice.log\n")
					write(d, "memory.md", "# memory\n")
					git(d, "checkout", "-q", "-B", "main")
					git(d, "add", "-A")
					git(d, "commit", "-q", "-m", "base")
					git(d, "push", "-q", "-u", "origin", "main")
				}
			}
			write(other, "memory.md", "# memory\nfrom the other home\n")
			git(other, "commit", "-q", "-am", "other")
			git(other, "push", "-q")

			ta, seen := newApp(t, ""), ""
			ta.login(t)
			ta.client = memoryModel{filepath.Join(dir, "memory.md"), &seen}
			if c.lane {
				m, err := vessel.Read(dir)
				if err != nil {
					t.Fatal(err)
				}
				_ = os.MkdirAll(filepath.Join(dir, "run", "captain"), 0o755)
				write(dir, "run/captain/m1", "(id 9)\ncaptain: hello lane")
				ta.laneTurn(context.Background(), dir, m, filepath.Join(dir, "run", "captain", "m1"))
			} else {
				c.put(t, ta, dir)
				if !ta.ownTurn(context.Background(), dir) {
					t.Fatalf("the turn failed: %s", ta.err.String())
				}
			}
			if seen == "" {
				t.Fatalf("no request: %s", ta.err.String())
			}
			if got := strings.Contains(seen, "from the other home"); got != c.before {
				t.Errorf("pulled before the first request: %v, want %v", got, c.before)
			}
			// after the turn both homes' lines are here and pushed
			here, _ := os.ReadFile(filepath.Join(dir, "memory.md"))
			for where, text := range map[string]string{"here": string(here), "pushed": git(bare, "show", "main:memory.md")} {
				if !strings.Contains(text, "from the other home") || !strings.Contains(text, "from the turn") {
					t.Errorf("memory.md %s after the turn: %q", where, text)
				}
			}
			tr, _ := os.ReadFile(filepath.Join(dir, "run", "trace.jsonl"))
			want := 0
			if c.before {
				want = 1
			}
			if n := strings.Count(string(tr), `"ev":"pull","ms":`); n != want {
				t.Errorf("%d pull lines in trace.jsonl, want %d: %s", n, want, tr)
			}
		})
	}
}
