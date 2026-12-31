package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// A keeper's own turn is the full turn: its conversation is kept from turn to turn, it has its
// say and remember tools, its intro (memory), and turn.lock and turn.log show the turn.
func TestKeeperTurnKeepsConversation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k")
	_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
	toml := "[vessel]\nname = \"k\"\nkind = \"keeper\"\npurpose = \"keeps a repo\"\n[content]\nmemory = \"memory.md\"\n" +
		"[allowed]\nfiles = { read = [\"**\"], write = [\"memory.md\", \"staged/**\"] }\nacts = [\"say\"]\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "memory.md"), []byte("the blue door"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{says("noted"), says("you said apple"),
		calls("1", "bash", map[string]string{"command": "echo x > ../outside.txt 2>&1"}),
		calls("2", "bash", map[string]string{"command": "echo hi > staged/in.txt 2>&1"}), says("tried")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "remember the word apple")
	ta.ownTurn(context.Background(), dir)
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "which word?")
	ta.ownTurn(context.Background(), dir)
	reqs := ta.client.(*fakeModel).reqs
	if len(reqs) != 2 {
		t.Fatalf("%d model calls", len(reqs))
	}
	if b, _ := json.Marshal(reqs[1].Messages); !strings.Contains(string(b), "remember the word apple") {
		t.Errorf("turn 2 has not turn 1: %s", b)
	}
	if !strings.Contains(reqs[1].System, "the blue door") {
		t.Errorf("no memory in the intro")
	}
	names := []string{}
	for _, d := range reqs[1].Tools {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "say") || !slices.Contains(names, "remember") || !slices.Contains(names, "bash") {
		t.Errorf("tools: %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "run", "turn.log")); !strings.HasPrefix(string(b), "which word?") {
		t.Errorf("turn.log: %q", b)
	}
	if exists(filepath.Join(dir, "run", "turn.lock")) || exists(filepath.Join(dir, "run", EndMark)) {
		t.Errorf("turn.lock or end left")
	}
	m, _ := vessel.Read(dir)
	if got := globRoots(dir, m.Write); len(got) != 2 || got[0] != filepath.Join(dir, "memory.md") || got[1] != filepath.Join(dir, "staged") {
		t.Errorf("write roots: %v", got)
	}
	if got := globRoots(dir, m.Read); len(got) != 1 || got[0] != dir {
		t.Errorf("read roots: %v", got)
	}
	// its shell writes in its own folder, never outside it
	_ = os.MkdirAll(filepath.Join(dir, "staged"), 0o755)
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "try the shell")
	ta.ownTurn(context.Background(), dir)
	if exists(filepath.Join(filepath.Dir(dir), "outside.txt")) || !exists(filepath.Join(dir, "staged", "in.txt")) {
		t.Errorf("outside written %v, inside written %v", exists(filepath.Join(filepath.Dir(dir), "outside.txt")), exists(filepath.Join(dir, "staged", "in.txt")))
	}
	if b, _ := json.Marshal(ta.client.(*fakeModel).reqs[3].Messages); !strings.Contains(string(b), "refused") {
		t.Errorf("the outside write was not refused: %s", b)
	}
}
