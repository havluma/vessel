package runner

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// reachSea is a sea with a deckhand dh (child of boss, a keeper) and another keeper keel, both alive.
func reachSea(t *testing.T) (sea, dh string) {
	sea = t.TempDir()
	dh, work := filepath.Join(sea, "dh"), filepath.Join(sea, "work")
	for _, d := range []string{filepath.Join(dh, "run"), work, filepath.Join(sea, "boss", "run"), filepath.Join(sea, "keel", "run")} {
		_ = os.MkdirAll(d, 0o755)
	}
	toml := "[vessel]\nname = \"dh\"\nkind = \"deckhand\"\npurpose = \"a chore\"\nwork = " + strconvQ(work) + "\n[needs]\nmodel = \"haiku\"\n[allowed]\nfiles = { write = [" + strconvQ(work) + "] }\n"
	_ = os.WriteFile(filepath.Join(dh, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dh, "PURPOSE.md"), []byte("You are a deckhand."), 0o644)
	_ = os.WriteFile(filepath.Join(dh, "run", "parent"), []byte("boss\n"), 0o644)
	for _, k := range []string{"boss", "keel"} {
		_ = os.WriteFile(filepath.Join(sea, k, "PURPOSE.md"), []byte("p"), 0o644)
		_ = os.WriteFile(filepath.Join(sea, k, "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: say starts nothing
	}
	return sea, dh
}

// deckhandRound is one whole turn of the deckhand dh on prompt in which the model calls tool with in;
// it returns the tool names the model was offered.
func deckhandRound(t *testing.T, dh, prompt, tool string, in map[string]string) (names []string) {
	t.Helper()
	ta := newApp(t, "")
	ta.login(t)
	fm := &fakeModel{steps: []oar.Response{calls("c1", tool, in), says("DONE: ok")}}
	ta.client = fm
	m, err := vessel.Read(dh)
	if err == nil {
		_, err = ta.fullTurn(context.Background(), dh, m, prompt)
	}
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range fm.reqs[0].Tools {
		names = append(names, d.Name)
	}
	return names
}

// A deckhand's say with `to` names another vessel reaches it and not the parent; no `to` is the parent; a say
// beside the parent in a turn that heard lifted lines is refused (hop limit); another's deckhand is refused.
func TestDeckhandSaysBeside(t *testing.T) {
	sea, dh := reachSea(t)
	deckhandRound(t, dh, "go", "say", map[string]string{"to": "keel", "text": "for keel"})
	if got := takeInbox(filepath.Join(sea, "keel", "run", "inbox")); !strings.Contains(got, "for keel") {
		t.Errorf("keel's inbox: %q", got)
	}
	if got := takeInbox(filepath.Join(sea, "boss", "run", "inbox")); got != "" {
		t.Errorf("the parent heard a say meant for keel: %q", got)
	}
	deckhandRound(t, dh, "go", "say", map[string]string{"text": "for boss"})
	if got := takeInbox(filepath.Join(sea, "boss", "run", "inbox")); !strings.Contains(got, "for boss") {
		t.Errorf("the parent's inbox: %q", got)
	}
	deckhandRound(t, dh, HopMark+" lines", "say", map[string]string{"to": "keel", "text": "again"})
	if got := takeInbox(filepath.Join(sea, "keel", "run", "inbox")); got != "" {
		t.Errorf("keel heard a hop-2 say: %q", got)
	}
	deckhandRound(t, dh, HopMark+" lines", "say", map[string]string{"text": "report"})
	if got := takeInbox(filepath.Join(sea, "boss", "run", "inbox")); !strings.Contains(got, "report") {
		t.Errorf("a report to the parent in a hop-1 turn: %q", got)
	}
}

// A deckhand of a harbor that says to a sibling harbor at another place (a name with "·", or written with "-")
// is heard in its parent harbor's voice, from the deckhand; a hop-2 say is refused.
func TestDeckhandSaysSiblingHarbor(t *testing.T) {
	sea, dh := reachSea(t)
	harbor := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(harbor, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"harbor-vant\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dh, "run", "parent"), []byte("harbor\n"), 0o644)
	ta := newApp(t, "")
	ta.vars[SeaEnv], ta.vars[HarborEnv] = sea, harbor
	for _, to := range []string{"harbor-vant·laptop", "harbor-vant-laptop"} {
		out, err := ta.say(dh, to, "tell", "hello far harbor")
		if err != nil || !strings.Contains(out, "harbor-vant·laptop in your voice") {
			t.Fatalf("say to %s: %q %v", to, out, err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(harbor, "voice.log"))
	if got := string(b); strings.Count(got, "hello far harbor") != 2 || !strings.Contains(got, "from dh → harbor-vant-laptop]") {
		t.Errorf("the parent harbor's voice: %q", got)
	}
	ta.vars[HopEnv] = "1"
	if _, err := ta.say(dh, "harbor-vant·laptop", "tell", "again"); err == nil {
		t.Error("a hop-2 say to a sibling harbor was delivered")
	}
}

// A deckhand's say to a sibling its parent harbor lists goes over the link into that sibling's inbox, from
// the harbor (the answer comes back to it) with the deckhand named before the text; a broken link is an
// error and no voice line; a hop-2 say is refused and nothing is sent.
func TestDeckhandSaysListedSibling(t *testing.T) {
	laptop, vant := twoHarbors(t)
	sea, dh := reachSea(t)
	_ = os.WriteFile(filepath.Join(dh, "run", "parent"), []byte("harbor\n"), 0o644)
	ta := newApp(t, "")
	ta.vars[SeaEnv], ta.vars[HarborEnv] = sea, laptop
	var sent [][]string
	var broken error
	link := remote // twoHarbors puts the real one back
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		sent = append(sent, append([]string{host}, args...))
		if broken != nil {
			return broken
		}
		return link(ctx, host, args, in, out)
	}
	for _, to := range []string{"harbor·vant", "harbor-vant"} {
		sent = nil
		out, err := ta.say(dh, to, "ask", "hello from "+to)
		if err != nil || !strings.Contains(out, "delivered to harbor·vant") {
			t.Errorf("say to %s: %q %v", to, out, err)
		}
		want := []string{"vant@vant", "append", filepath.ToSlash(vant), "ask", "--from", "harbor·laptop", "--file", "-"}
		if len(sent) != 1 || !slices.Equal(sent[0], want) {
			t.Errorf("say to %s: over the link %q, want once %q", to, sent, want)
		}
		if in := takeInbox(filepath.Join(vant, "run", "inbox")); !strings.Contains(in, "[ask from harbor-laptop]\n[dh] hello from "+to) {
			t.Errorf("say to %s: the sibling's inbox: %q", to, in)
		}
		if v := readFile(t, filepath.Join(laptop, "voice.log")); strings.Count(v, "[ask from dh → harbor-vant] hello from "+to) != 1 {
			t.Errorf("say to %s: the parent harbor's voice: %q", to, v)
		}
	}

	broken = errors.New("link down")
	out, err := ta.say(dh, "harbor·vant", "ask", "lost words")
	if !errors.Is(err, broken) || strings.Contains(out, "delivered") {
		t.Errorf("a say over a broken link: %q %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(laptop, "voice.log")); strings.Contains(string(b), "lost words") {
		t.Errorf("a say that did not arrive is in the harbor's voice: %q", b)
	}

	broken, sent = nil, nil
	ta.vars[HopEnv] = "1"
	if out, err := ta.say(dh, "harbor·vant", "ask", "hop two"); err == nil || !strings.Contains(err.Error(), "refused") || out != "" {
		t.Errorf("a hop-2 say: %q %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(laptop, "voice.log")); len(sent) != 0 || strings.Contains(string(b), "hop two") {
		t.Errorf("a hop-2 say went out: link %q, voice %q", sent, b)
	}
}

// A deckhand can branch off: at depth 1 it has a chore tool whose child is its own (parent: itself,
// its model by default); that child (depth 2) has none; and the deckhand does not end while the child lives.
func TestDeckhandBranchesOff(t *testing.T) {
	sea, dh := reachSea(t)
	old := liveExe
	liveExe = func() (string, error) { return "", errors.New("no live in a test") } // the spawn stops after the child is made
	t.Cleanup(func() { liveExe = old })
	names := deckhandRound(t, dh, "go", "chore", map[string]string{"name": "kid", "text": "a sub chore"})
	if !slices.Contains(names, "chore") {
		t.Errorf("a deckhand's tools %v lack chore", names)
	}
	kid := filepath.Join(sea, "kid")
	if p := parentOf(kid); p != "dh" {
		t.Errorf("the child's parent %q, want dh", p)
	}
	if m, err := vessel.Read(kid); err != nil || m.Kind != DeckhandKind || m.Model != "haiku" {
		t.Errorf("the child: %+v %v", m, err)
	}
	if names := deckhandRound(t, kid, "go", "say", map[string]string{"text": "hi"}); slices.Contains(names, "chore") || !slices.Contains(names, "say") {
		t.Errorf("a child deckhand's tools %v: chore only at depth 1, say always", names)
	}
	deckhandAfter(dh, "DONE: x", nil)
	if exists(filepath.Join(dh, "run", EndMark)) {
		t.Error("the deckhand ends while its child lives")
	}
	if w := vessel.Waits(dh); len(w) != 1 || w[0].Child != "kid" {
		t.Errorf("its waits: %+v", w)
	}
	_ = os.RemoveAll(kid) // the child is gone (washed): the wait is over, and it ends
	ta := newApp(t, "")
	ta.fireWaits(dh, time.Now())
	deckhandAfter(dh, "DONE: x", nil)
	if !exists(filepath.Join(dh, "run", EndMark)) {
		t.Error("the deckhand does not end when its child is gone")
	}
}
