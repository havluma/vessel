package runner

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/havluma/vessel"
)

// A harbor's chore gives its deckhand the harbor's friend paths (host:/path) besides its work
// folder, not its local write folders.
func TestChoreInheritsFriendPaths(t *testing.T) {
	root := t.TempDir()
	sea, harbor := filepath.Join(root, "vessels"), filepath.Join(root, "harbor")
	_ = os.MkdirAll(filepath.Join(sea, "d1"), 0o755) // there already: the spawn stops, the staged folder stays
	ta := newApp(t, "")
	ta.vars[SeaEnv] = sea
	friend := "vant@vant:/home/vant/.local/bin/**"
	m := vessel.Manifest{Name: "harbor", Write: []string{"./**", friend, "C:/Users/x/config.toml", "/etc/x"}}
	if err := ta.chore(harbor, m, "d1", "a chore", "m", "#l6"); err == nil {
		t.Fatal("the spawn into a folder that is there passed")
	}
	if b, _ := os.ReadFile(filepath.Join(harbor, "run", "staged", "d1", "run", "chainline")); string(b) != "l6\n" {
		t.Errorf("run/chainline %q, want l6", b)
	}
	if err := ta.chore(harbor, m, "d2", "a chore", "m", "bad id"); err == nil {
		t.Error("a bad step id passed")
	}
	got, err := vessel.Read(filepath.Join(harbor, "run", "staged", "d1"))
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.ToSlash(filepath.Join(sea, "d1", "work"))
	if want := []string{work, friend}; !slices.Equal(got.Write, want) {
		t.Errorf("write %q, want %q", got.Write, want)
	}
}
