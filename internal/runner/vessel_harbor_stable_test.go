package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/oar"
)

// A harbor's system prompt is the same from turn to turn (no minute clock, no last words, so
// its prompt cache holds when voice.log gains a line); the clock is the turn prompt's first line.
func TestHarborIntroStable(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	toml := "[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[allowed]\nacts = [\"say\", \"answer\"]\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "voice.log"), []byte("first words\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("one"), says("two")}}
	inbox := filepath.Join(dir, "run", "inbox")
	_ = addInbox(inbox, "captain: hello")
	ta.ownTurn(context.Background(), dir)
	_ = os.WriteFile(filepath.Join(dir, "voice.log"), []byte("first words\nnew words after\n"), 0o644)
	_ = addInbox(inbox, "captain: again")
	ta.ownTurn(context.Background(), dir)
	reqs := ta.client.(*fakeModel).reqs
	if len(reqs) < 2 {
		t.Fatalf("want two turns, got %d requests", len(reqs))
	}
	if reqs[0].System != reqs[1].System || strings.Contains(reqs[0].System, "new words after") || strings.Contains(reqs[0].System, "last words") {
		t.Errorf("the harbor's system prompt changed between turns or holds voice.log:\n%s\n---\n%s", reqs[0].System, reqs[1].System)
	}
	if first := reqs[0].Messages[0].Content[0].Text; !strings.HasPrefix(first, "It is ") {
		t.Errorf("the turn prompt does not start with the clock: %q", first)
	}
}
