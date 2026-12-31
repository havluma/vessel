package runner

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// A harbor turn the model refuses (no text, no error: vant, 27 Nov) is not ok; one with words is.
func TestOwnTurnRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{{StopReason: "refusal", Message: oar.Message{Role: "assistant"}}, says("a thought")}}
	inbox := filepath.Join(dir, "run", "inbox")
	_ = addInbox(inbox, tidewaterText)
	if ta.ownTurn(context.Background(), dir) {
		t.Error("a refused turn is ok")
	}
	_ = addInbox(inbox, tidewaterText)
	if !ta.ownTurn(context.Background(), dir) {
		t.Error("a turn with words is not ok")
	}
}

// vessel revive starts the harbor and the sea's vessels whose lock is dead and whose inbox is not
// empty; one with no lock, an empty inbox or a live process stays as it is.
func TestRevive(t *testing.T) {
	v, _ := selfUp(t) // the sea's folder v, and a liveExe that leaves run/restarted
	sea := filepath.Dir(v)
	home := filepath.Dir(sea)
	harbor := filepath.Join(home, "harbor")
	mk := func(dir, lock string, msg bool) {
		_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
		if lock != "" {
			_ = os.WriteFile(filepath.Join(dir, "run", LiveLock), []byte(lock), 0o644)
		}
		if msg {
			_ = addInbox(filepath.Join(dir, "run", "inbox"), "hello")
		}
	}
	mk(harbor, "999999", true)
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	mk(v, "999999", true)
	mk(filepath.Join(sea, "empty"), "999999", false)
	mk(filepath.Join(sea, "ended"), "", true)
	mk(filepath.Join(sea, "living"), strconv.Itoa(os.Getpid()), true)
	ta := newApp(t, "")
	ta.vars[SeaEnv] = sea
	if code := ta.main(context.Background(), []string{"revive", harbor}); code != 0 {
		t.Fatalf("revive ended with %d: %s", code, ta.err.String())
	}
	waitFile(t, filepath.Join(harbor, "run", "restarted"), "the harbor did not start: "+ta.out.String())
	waitFile(t, filepath.Join(v, "run", "restarted"), "the vessel did not start: "+ta.out.String())
	time.Sleep(200 * time.Millisecond)
	for _, n := range []string{"empty", "ended", "living"} {
		if exists(filepath.Join(sea, n, "run", "restarted")) {
			t.Errorf("%s started", n)
		}
	}
}

// After a reboot the harbor has a stale lock and an empty inbox: revive still starts it (q7, 30 Nov).
func TestReviveHarborEmptyInbox(t *testing.T) {
	v, _ := selfUp(t)
	sea := filepath.Dir(v)
	harbor := filepath.Join(filepath.Dir(sea), "harbor")
	_ = os.MkdirAll(filepath.Join(harbor, "run", "inbox"), 0o755)
	_ = os.WriteFile(filepath.Join(harbor, "run", LiveLock), []byte("999999"), 0o644)
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.vars[SeaEnv] = sea
	if code := ta.main(context.Background(), []string{"revive", harbor}); code != 0 {
		t.Fatalf("revive ended with %d: %s", code, ta.err.String())
	}
	waitFile(t, filepath.Join(harbor, "run", "restarted"), "the harbor did not start: "+ta.out.String())
}

// A tidewater link that ends empty ("·") leaves its prompt and answer out of the kept history, the log keeps
// them; a link with words stays.
func TestOwnTurnForgetsEmptyLink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("·"), says("a thought"), says("·")}}
	inbox, conv := filepath.Join(dir, "run", "inbox"), filepath.Join(dir, "run", "conversation.jsonl")
	for i, want := range []int{0, 2, 2} { // messages kept after each link
		_ = addInbox(inbox, tidewaterText)
		ta.ownTurn(context.Background(), dir)
		if msgs, _, _, _ := oar.Restore(conv); len(msgs) != want {
			t.Errorf("link %d: %d messages kept, want %d", i+1, len(msgs), want)
		}
	}
	if b, _ := os.ReadFile(conv); strings.Count(string(b), `"ev":"user"`) != 3 {
		t.Error("the log lost a link")
	}
}

// A forget of an empty tidewater link lands in run/trace.jsonl as a forget line.
func TestOwnTurnTracesForget(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("·")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), tidewaterText)
	ta.ownTurn(context.Background(), dir)
	if b, _ := os.ReadFile(filepath.Join(dir, "run", "trace.jsonl")); !strings.Contains(string(b), `"ev":"forget"`) {
		t.Errorf("no forget line in trace.jsonl: %q", b)
	}
}

// A tidewater link runs on tidewater_model; any other message on the normal one; run/tidewater.full
// makes one link normal and is removed.
func TestTideModel(t *testing.T) {
	run := t.TempDir()
	m := vessel.Manifest{Model: "normal", TidewaterModel: "cheap"}
	full := filepath.Join(run, "tidewater.full")
	if got := tideModel(run, tidewaterText, m).Model; got != "cheap" {
		t.Errorf("tidewater link ran on %q", got)
	}
	if got := tideModel(run, "hello", m).Model; got != "normal" {
		t.Errorf("a message ran on %q", got)
	}
	if got := tideModel(run, tidewaterText, vessel.Manifest{Model: "normal"}).Model; got != "normal" {
		t.Errorf("no tidewater_model: ran on %q", got)
	}
	_ = os.WriteFile(full, nil, 0o644)
	if got := tideModel(run, tidewaterText, m).Model; got != "normal" || exists(full) {
		t.Errorf("tidewater.full: ran on %q, file left %v", got, exists(full))
	}
	if got := tideModel(run, tidewaterText, m).Model; got != "cheap" {
		t.Errorf("the link after tidewater.full ran on %q", got)
	}
}

// A child whose turn ends on a waiting line waits on purpose: no stall nudge; any other final text is nudged.
func TestOwnTurnWaitLineNoNudge(t *testing.T) {
	for final, nudged := range map[string]bool{"done with the PR\n⌛ waiting on review of PR #12\n": false, "Waits on the captain": false, "I am done": true} {
		dir := filepath.Join(t.TempDir(), "child")
		_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "run", "parent"), []byte("p\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"child\"\npurpose = \"p\"\n"), 0o644)
		ta := newApp(t, "")
		ta.login(t)
		ta.vars[SeaEnv] = t.TempDir()
		ta.client = &fakeModel{steps: []oar.Response{says(final)}}
		_ = addInbox(filepath.Join(dir, "run", "inbox"), "go")
		ta.ownTurn(context.Background(), dir)
		if got := takeInbox(filepath.Join(dir, "run", "inbox")) == stallNudge; got != nudged {
			t.Errorf("final %q: nudged %v, want %v", final, got, nudged)
		}
	}
}

// A child (run/parent, not a deckhand) sees its end-of-turn rule in each turn prompt; a top vessel does not.
func TestOwnTurnChildRule(t *testing.T) {
	const rule = "End this turn with a wake set, an end, or a last line starting ⌛ waiting on <who>."
	for _, child := range []bool{true, false} {
		dir := filepath.Join(t.TempDir(), "child")
		_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
		if child {
			_ = os.WriteFile(filepath.Join(dir, "run", "parent"), []byte("p\n"), 0o644)
		}
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"child\"\npurpose = \"p\"\n"), 0o644)
		ta := newApp(t, "")
		ta.login(t)
		ta.vars[SeaEnv] = t.TempDir()
		fm := &fakeModel{steps: []oar.Response{says("⌛ waiting on p")}}
		ta.client = fm
		_ = addInbox(filepath.Join(dir, "run", "inbox"), "go")
		ta.ownTurn(context.Background(), dir)
		if len(fm.reqs) == 0 {
			t.Fatalf("child %v: the model got no request", child)
		}
		var got []string
		for _, m := range fm.reqs[0].Messages {
			for _, b := range m.Content {
				got = append(got, b.Text)
			}
		}
		prompt := strings.Join(got, "\n")
		t.Logf("child %v: the model got %q", child, prompt)
		if strings.Contains(prompt, rule) != child {
			t.Errorf("child %v: rule in prompt %v, want %v", child, !child, child)
		}
	}
}

// A coarse clock (Windows) gives quick adds the same time: none is lost, and they keep their order.
func TestAddInboxQuick(t *testing.T) {
	inbox := filepath.Join(t.TempDir(), "inbox")
	var want []string
	for i := range 200 {
		want = append(want, strconv.Itoa(i))
		if err := addInbox(inbox, strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if got := takeInbox(inbox); got != strings.Join(want, "\n\n") {
		t.Errorf("quick adds lost or out of order: %q", got)
	}
}

// A child with nothing that starts it again stalls; an open wait or a message does not.
func TestStalled(t *testing.T) {
	run := filepath.Join(t.TempDir(), "run")
	if err := os.MkdirAll(filepath.Join(run, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	if stalled(run) {
		t.Error("a vessel with no parent stalled")
	}
	_ = os.WriteFile(filepath.Join(run, "parent"), []byte("p\n"), 0o644)
	if !stalled(run) {
		t.Error("a child with nothing waiting did not stall")
	}
	_ = os.WriteFile(filepath.Join(run, "waits.json"), []byte(`[{"id":1,"met":"2026-11-24T10:00:00Z"},{"id":2}]`), 0o644)
	if stalled(run) {
		t.Error("a child with an open wait stalled")
	}
	_ = os.Remove(filepath.Join(run, "waits.json"))
	_ = addInbox(filepath.Join(run, "inbox"), "a")
	_ = addInbox(filepath.Join(run, "inbox"), "b")
	if stalled(run) || takeInbox(filepath.Join(run, "inbox")) != "a\n\nb" || oldest(filepath.Join(run, "inbox")) != "" {
		t.Error("the inbox is not taken as one, oldest first")
	}
	for in, want := range map[string]string{"Nothing.": "", "a\n\nb\nc\nd": "a\nb\nc", "": ""} {
		if got := learnedLines(in); got != want {
			t.Errorf("learnedLines(%q) = %q, want %q", in, got, want)
		}
	}
}

// A vessel ends once: a second end (the live loop's and endCmd's, 5 Dec) tells its parent nothing again.
func TestEndOnce(t *testing.T) {
	sea := t.TempDir()
	parent, child := filepath.Join(sea, "p"), filepath.Join(sea, "c")
	_ = os.MkdirAll(filepath.Join(parent, "run", "inbox"), 0o755)
	_ = os.WriteFile(filepath.Join(parent, "vessel.toml"), []byte("[vessel]\nname = \"p\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(parent, "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: no process starts
	_ = os.MkdirAll(filepath.Join(child, "run", "inbox"), 0o755)
	_ = os.WriteFile(filepath.Join(child, "vessel.toml"), []byte("[vessel]\nname = \"c\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(child, "run", "parent"), []byte("p\n"), 0o644)
	_ = os.WriteFile(filepath.Join(child, "run", "answer.md"), []byte("DONE: it is made\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir() // not its sea: its folder stays for the second end
	ta.client = &fakeModel{steps: []oar.Response{says("a lesson"), says("a lesson")}}
	for range 2 {
		_ = ta.end(context.Background(), child)
	}
	ents, _ := os.ReadDir(filepath.Join(parent, "run", "inbox"))
	ended := 0
	for _, e := range ents {
		if b, _ := os.ReadFile(filepath.Join(parent, "run", "inbox", e.Name())); strings.Contains(string(b), "Your child c ended") {
			ended++
		}
	}
	if ended != 1 {
		t.Errorf("the parent was told %d times that c ended, want 1", ended)
	}
}
