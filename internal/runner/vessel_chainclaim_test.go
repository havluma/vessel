package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/vessel"
)

// A refused bound chore leaves a "chore refused" line in the log.
func TestChainClaimRefusalLogged(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	bare, harbor := filepath.Join(root, "bare.git"), filepath.Join(root, "harbor")
	for _, a := range [][]string{{"init", "-q", "--bare", bare}, {"init", "-q", harbor}, {"-C", harbor, "remote", "add", "origin", bare}} {
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	if err := os.MkdirAll(filepath.Join(harbor, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(harbor, "notes", "score.md"), []byte("- [x] V1 done #v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.vars[SeaEnv] = filepath.Join(root, "sea")
	if err := ta.chore(harbor, vessel.Manifest{Name: "harbor"}, "d1", "a chore", "m", "#v1"); err == nil {
		t.Fatal("a done step passed")
	}
	if want := "chore refused: line v1 step #v1 is done"; !strings.Contains(ta.err.String(), want) {
		t.Errorf("log %q lacks %q", ta.err.String(), want)
	}
}

// A bound chore starts only on an open step of its own place.
func TestChainClaim(t *testing.T) {
	chain := "- [x] V1 done #v1\n- [ ] V2 @harbor laptop's #v2\n- [ ] V3 @harbor-vant mine #v3\n- [ ] V4 both #v4\n"
	for id, ok := range map[string]bool{"v1": false, "v2": false, "v3": true, "v4": true, "v9": false} {
		if err := chainClaim(chain, id, "harbor-vant"); (err == nil) != ok {
			t.Errorf("#%s: err %v, want ok %v", id, err, ok)
		}
	}
	if err := chainClaim(chain, "v2", "harbor"); err != nil {
		t.Errorf("laptop on its own step: %v", err)
	}
}
