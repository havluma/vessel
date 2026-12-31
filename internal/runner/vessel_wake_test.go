package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/vessel"
)

// A deckhand that ended but kept its folder (unsaved work) fires the wait at once, not at a trim.
func TestWakeDeckhandEndedKeptFolder(t *testing.T) {
	ta := newApp(t, "")
	root := t.TempDir()
	dir, sea := filepath.Join(root, "harbor"), filepath.Join(root, "vessels")
	ta.vars[SeaEnv] = sea
	kid := filepath.Join(sea, "kid")
	for _, d := range []string{dir, filepath.Join(kid, "run")} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(kid, "vessel.toml"), []byte("[vessel]\nname = \"kid\"\nkind = \"deckhand\"\npurpose = \"a chore\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(kid, "run", LiveLock), []byte("1"), 0o644)
	vessel.SetState(kid, "turn: a chore")
	if err := ta.wakeCmd([]string{dir, "--for", "kid"}); err != nil {
		t.Fatal(err)
	}
	ta.fireWaits(dir, time.Now())
	if len(vessel.Waits(dir)) != 1 {
		t.Fatalf("a working deckhand counted as gone: %+v", vessel.Waits(dir))
	}
	_ = os.Remove(filepath.Join(kid, "run", LiveLock))
	vessel.SetState(kid, "made: did it")
	ta.fireWaits(dir, time.Now())
	if len(vessel.Waits(dir)) != 0 {
		t.Fatalf("the deckhand ended (folder kept) but the wait stayed: %+v", vessel.Waits(dir))
	}
}

// A child that lives in the sea ($VESSEL_SEA/<name>), not beside the waiter, can be waited for.
func TestWakeChildInSea(t *testing.T) {
	ta := newApp(t, "")
	root := t.TempDir()
	dir, sea := filepath.Join(root, "harbor"), filepath.Join(root, "vessels")
	ta.vars[SeaEnv] = sea
	for _, d := range []string{dir, filepath.Join(sea, "kid", "run")} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	if err := ta.wakeCmd([]string{dir, "--for", "kid"}); err != nil {
		t.Fatal(err)
	}
	ta.fireWaits(dir, time.Now())
	if len(vessel.Waits(dir)) != 1 {
		t.Fatalf("a living child in the sea counted as gone: %+v", vessel.Waits(dir))
	}
	_ = os.RemoveAll(filepath.Join(sea, "kid", "run"))
	ta.fireWaits(dir, time.Now())
	if len(vessel.Waits(dir)) != 0 {
		t.Fatalf("the child in the sea ended but the wait stayed: %+v", vessel.Waits(dir))
	}
}

func TestWake(t *testing.T) {
	ta := newApp(t, "")
	sea := t.TempDir()
	dir, child := filepath.Join(sea, "a"), filepath.Join(sea, "a.c")
	for _, d := range []string{dir, filepath.Join(child, "run")} {
		_ = os.MkdirAll(d, 0o755)
	}
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n\n[allowed]\ncommands = [\"cat *\"]\n"), 0o644)
	f := filepath.Join(sea, "f.txt")
	_ = os.WriteFile(f, []byte("one"), 0o644)
	inbox := func() string { return takeInbox(filepath.Join(dir, "run", "inbox")) }
	if err := ta.wakeCmd([]string{dir, "--when-cmd", "rm -r x"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("a command not allowed: %v", err)
	}
	if err := ta.wakeCmd([]string{dir, "--for", "nobody"}); err == nil {
		t.Fatal("a child that is not there was taken")
	}
	for _, args := range [][]string{{"--in", "1h", "--then", "look"}, {"--when-cmd", "cat " + filepath.ToSlash(f)}, {"--for", "c"}} {
		if err := ta.wakeCmd(append([]string{dir}, args...)); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	if due := ta.fireWaits(dir, now); inbox() != "" || len(vessel.Waits(dir)) != 3 || !due.Before(now.Add(liveTick+time.Second)) {
		t.Fatalf("fired at once, or lost a wait: %+v", vessel.Waits(dir))
	}
	_ = os.WriteFile(f, []byte("two"), 0o644)
	ta.fireWaits(dir, now.Add(30*time.Second)) // not a minute yet: the command does not run
	if s := inbox(); s != "" {
		t.Fatalf("ran before its minute: %q", s)
	}
	ta.fireWaits(dir, now.Add(liveTick))
	if s := inbox(); !strings.Contains(s, "[wake 2]") || !strings.Contains(s, "two") {
		t.Fatalf("the change did not fire: %q", s)
	}
	_ = os.RemoveAll(filepath.Join(child, "run"))
	ta.fireWaits(dir, now.Add(2*liveTick))
	if s := inbox(); !strings.Contains(s, "your child a.c ended") {
		t.Fatalf("the child's end did not fire: %q", s)
	}
	ta.fireWaits(dir, now.Add(2*time.Hour))
	if s := inbox(); !strings.Contains(s, "time is up") || !strings.Contains(s, ". look\n") || len(vessel.Waits(dir)) != 0 {
		t.Fatalf("the time did not fire: %q, left %+v", s, vessel.Waits(dir))
	}
}

// --list prints the pending waits, one a line, or none.
func TestWakeList(t *testing.T) {
	ta := newApp(t, "")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n"), 0o644)
	if err := ta.wakeCmd([]string{dir, "--list"}); err != nil || ta.out.String() != "none\n" {
		t.Fatalf("empty list: %q %v", ta.out.String(), err)
	}
	if err := ta.wakeCmd([]string{dir, "--in", "1h", "--then", strings.Repeat("x", 70)}); err != nil {
		t.Fatal(err)
	}
	ta.out.Reset()
	if err := ta.wakeCmd([]string{dir, "--list"}); err != nil {
		t.Fatal(err)
	}
	if s := ta.out.String(); !strings.HasPrefix(s, "1 at ") || !strings.Contains(s, strings.Repeat("x", 60)+"…") || strings.Count(s, "\n") != 1 {
		t.Fatalf("list: %q", s)
	}
}

// A deckhand's final DONE: report drops its own waits (no stale wake after its work); a
// wait for a child stays, and a QUESTION: keeps them.
func TestWakeClearedOnFinalReport(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	set := func() {
		_ = vessel.ChangeWaits(dir, func([]vessel.Wait) []vessel.Wait {
			return []vessel.Wait{{ID: 1, Until: time.Now().Add(time.Hour)}, {ID: 2, Child: "kid"}}
		})
	}
	set()
	deckhandAfter(dir, "QUESTION: which one?", nil)
	if len(vessel.Waits(dir)) != 2 {
		t.Fatalf("a question dropped waits: %+v", vessel.Waits(dir))
	}
	deckhandAfter(dir, "did it\nDONE: all merged", nil)
	if ws := vessel.Waits(dir); len(ws) != 1 || ws[0].Child != "kid" || exists(filepath.Join(dir, "run", EndMark)) {
		t.Fatalf("after DONE: %+v", ws)
	}
}

// A --when-cmd gets the tools' env: no model key, no [[mcp]] header env (its output goes to the model).
func TestWakeCmdEnvNoKeys(t *testing.T) {
	t.Setenv("APP_TOOLS_KEY", "x")
	t.Setenv("ANTHROPIC_API_KEY", "y")
	ta := newApp(t, "")
	ta.environ = os.Environ()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n\n[allowed]\ncommands = [\"env\"]\n\n[every]\ne = { run = \"env\", every = \"1m\" }\n\n[[mcp]]\nname = \"app\"\nurl = \"https://example.invalid/mcp\"\nheaders = { \"X-Tools-Key\" = \"APP_TOOLS_KEY\" }\n"), 0o644)
	if err := ta.wakeCmd([]string{dir, "--when-cmd", "env"}); err != nil {
		t.Fatal(err)
	}
	ws := vessel.Waits(dir)
	if len(ws) != 1 || ws[0].Out == nil {
		t.Fatalf("no wait: %+v", ws)
	}
	out := *ws[0].Out
	if strings.Contains(out, "APP_TOOLS_KEY=") || strings.Contains(out, "ANTHROPIC_API_KEY=") || !strings.Contains(out, "PATH=") {
		t.Fatalf("when_cmd env leaks a key or lost PATH: %q", out)
	}
	now := time.Now()
	ta.runEvery(dir, now)
	ta.runEvery(dir, now.Add(2*time.Minute))
	if b, _ := os.ReadFile(filepath.Join(dir, "run", "every-e.log")); strings.Contains(string(b), "APP_TOOLS_KEY=") || strings.Contains(string(b), "ANTHROPIC_API_KEY=") || !strings.Contains(string(b), "PATH=") {
		t.Fatalf("[every] env leaks a key or lost PATH: %q", b)
	}
}

// --when-cmd runs the command once when the wait is set: the reply says what it printed, and that is the baseline.
func TestWakeCmdBaselineAtSet(t *testing.T) {
	ta := newApp(t, "")
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n\n[allowed]\ncommands = [\"echo *\"]\n"), 0o644)
	if err := ta.wakeCmd([]string{dir, "--when-cmd", "echo hello"}); err != nil {
		t.Fatal(err)
	}
	ws := vessel.Waits(dir)
	if !strings.Contains(ta.out.String(), "now: hello") || len(ws) != 1 || ws[0].Out == nil || strings.TrimSpace(*ws[0].Out) != "hello" || ws[0].Last.IsZero() {
		t.Fatalf("no baseline at set: reply %q, waits %+v", ta.out.String(), ws)
	}
}

// A fired wait's message lists the vessel's other pending waits (stale ones can be cancelled).
func TestWakeFiredListsPending(t *testing.T) {
	ta := newApp(t, "")
	dir := filepath.Join(t.TempDir(), "a")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"p\"\n"), 0o644)
	now := time.Now()
	_, _ = vessel.AddWait(dir, vessel.Wait{Until: now.Add(-time.Minute), Then: "look now"})
	later, _ := vessel.AddWait(dir, vessel.Wait{Until: now.Add(2 * time.Hour), Then: "check the PR review state after the long build"})
	ta.fireWaits(dir, now)
	want := "2 at " + later.Until.Format("Mon 15:04") + ": check the PR review state after the long…"
	if got := inboxText(t, dir); !strings.Contains(got, "[wake 1] The wait is over") || !strings.Contains(got, "\n"+want) {
		t.Fatalf("fired message %q does not list the pending wait %q", got, want)
	}
	_ = os.RemoveAll(filepath.Join(dir, "run", "inbox"))
	ta.fireWaits(dir, now.Add(3*time.Hour))
	if got := inboxText(t, dir); !strings.Contains(got, "[wake 2]") || !strings.HasSuffix(strings.TrimSpace(got), "none") {
		t.Fatalf("with no other wait the message should say none: %q", got)
	}
}
