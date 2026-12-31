package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

// A harbor (beside the sea, no ears model) hears every need said in the sea, poked by the speaker;
// a living vessel's run/state is the last thing it said, or its live loop's turn.
func TestHarborHearsNeeds(t *testing.T) {
	root := t.TempDir()
	sea, harbor := filepath.Join(root, "vessels"), filepath.Join(root, "harbor")
	k := filepath.Join(sea, "k")
	for _, d := range []string{filepath.Join(k, "run"), filepath.Join(harbor, "run", "inbox")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(k, "vessel.toml"), []byte("[vessel]\nname = \"k\"\nkind = \"keeper\"\npurpose = \"keeps K\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(harbor, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the harbor\"\n"), 0o644)
	ta := newApp(t, "")
	ta.vars[SeaEnv], ta.vars[HarborEnv] = sea, harbor
	t.Setenv("VESSEL_HARBOR", harbor)
	ctx := context.Background()
	if n, err := ta.hearPass(ctx, harbor); n != 0 || err != nil { // new ears hear from now on
		t.Fatal(n, err)
	}
	mk, _ := vessel.Read(k)
	_ = vessel.Say(k, mk, msg.Made, "", "built K")
	_ = vessel.Say(k, mk, msg.Need, "", "I need a token for K\nmore")
	_ = vessel.Say(k, mk, msg.Words, "", "thinking aloud")
	if s := vessel.State(k); !strings.HasSuffix(s, " need: I need a token for K") {
		t.Errorf("state %q", s)
	}
	if !exists(filepath.Join(harbor, "run", vessel.HearPoke)) {
		t.Error("the harbor is not poked")
	}
	n, err := ta.hearPass(ctx, harbor)
	got := takeInbox(filepath.Join(harbor, "run", "inbox"))
	if n != 1 || err != nil || !strings.Contains(got, `[need from k] "I need a token for K`) || strings.Contains(got, "built K") {
		t.Fatalf("lifted %d %v: %q", n, err, got)
	}
	if n, _ := ta.hearPass(ctx, harbor); n != 0 {
		t.Errorf("heard again: %d", n)
	}
	// a child's end reaches it with its report, even when its last turn fails (no login here)
	d := filepath.Join(sea, "d")
	_ = os.MkdirAll(filepath.Join(d, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(d, "vessel.toml"), []byte("[vessel]\nname = \"d\"\nkind = \"deckhand\"\npurpose = \"a chore\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(d, "run", "parent"), []byte("harbor\n"), 0o644)
	_ = os.WriteFile(filepath.Join(d, "run", "answer.md"), []byte("did it\nDONE: the chore\n"), 0o644)
	if err := ta.end(ctx, d); err != nil {
		t.Fatal(err)
	}
	if got := takeInbox(filepath.Join(harbor, "run", "inbox")); !strings.Contains(got, "Its report: DONE: the chore") {
		t.Errorf("the end: %q (%s)", got, ta.out.String())
	} else if strings.Contains(got, "(full:") {
		t.Errorf("a short report points to a file: %q", got)
	}
	// a report clipped at 300 bytes points to the whole answer, which wash keeps in the parent's run/children
	d2, long := filepath.Join(sea, "d2"), "DONE: "+strings.Repeat("long ", 80)
	_ = os.MkdirAll(filepath.Join(d2, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(d2, "vessel.toml"), []byte("[vessel]\nname = \"d2\"\nkind = \"deckhand\"\npurpose = \"a chore\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(d2, "run", "parent"), []byte("harbor\n"), 0o644)
	_ = os.WriteFile(filepath.Join(d2, "run", "answer.md"), []byte(long+"\n"), 0o644)
	if err := ta.end(ctx, d2); err != nil {
		t.Fatal(err)
	}
	if got := takeInbox(filepath.Join(harbor, "run", "inbox")); !strings.Contains(got, "… (full: run/children/d2.md)\n") {
		t.Errorf("the clipped end: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(harbor, "run", "children", "d2.md")); strings.TrimSpace(string(b)) != strings.TrimSpace(long) {
		t.Errorf("the harbor kept %q", b)
	}
}
