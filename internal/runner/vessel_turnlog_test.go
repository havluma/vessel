package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/oar"
)

// turn.log's first line is the whole prompt on one line (the console shows what a vessel thinks over).
func TestTurnLogKeepsLongPrompt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k")
	_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
	toml := "[vessel]\nname = \"k\"\nkind = \"keeper\"\npurpose = \"keeps a repo\"\n[allowed]\nfiles = { read = [\"**\"] }\nacts = [\"say\"]\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{says("ok")}}
	long := strings.Repeat("word ", 150) + "THE END"
	_ = addInbox(filepath.Join(dir, "run", "inbox"), strings.Replace(long, "word word", "word\nword", 1))
	ta.ownTurn(context.Background(), dir)
	b, _ := os.ReadFile(filepath.Join(dir, "run", "turn.log"))
	if first, _, _ := strings.Cut(string(b), "\n"); !strings.HasSuffix(first, "THE END") || strings.Contains(first, "…") {
		t.Errorf("turn.log first line: %q", first)
	}
}
