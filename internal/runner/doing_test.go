package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/havluma/oar"
)

// A bash call in a turn leaves one line in the vessel's doing.log: time, tab, the whole command (quoted when it has lines).
func TestTurnWritesDoingLog(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "k")
	_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
	toml := "[vessel]\nname = \"k\"\nkind = \"keeper\"\npurpose = \"keeps a repo\"\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{calls("1", "bash", map[string]string{"command": "echo hi\necho second"}), says("done")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "go")
	ta.ownTurn(context.Background(), dir)
	b, _ := os.ReadFile(filepath.Join(dir, "doing.log"))
	if f := strings.Split(strings.TrimSpace(string(b)), "\t"); len(f) != 2 || f[1] != strconv.Quote("echo hi\necho second") || !strings.Contains(f[0], "T") {
		t.Errorf("doing.log: %q", b)
	}
}

// A long command over two lines comes back whole from doing.log: nothing cut, no line lost.
func TestNoteDoingWholeCommand(t *testing.T) {
	dir := t.TempDir()
	cmd := strings.Repeat("a", 150) + "\n" + strings.Repeat("b", 149)
	args, _ := json.Marshal(map[string]string{"command": cmd})
	noteDoing(dir, oar.Event{Type: oar.EventToolStart, Tool: "bash", Args: args})
	b, err := os.ReadFile(filepath.Join(dir, "doing.log"))
	if err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSuffix(string(b), "\n")
	if strings.Contains(line, "\n") {
		t.Fatalf("doing.log has more than one line: %q", b)
	}
	_, got, _ := strings.Cut(line, "\t")
	if u, err := strconv.Unquote(got); err == nil {
		got = u
	}
	if got != cmd {
		t.Fatalf("doing.log command = %q (%d), want the whole %d-char command", got, len(got), len(cmd))
	}
}
