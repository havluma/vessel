package runner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/havluma/oar"
)

// A manifest's read = ["<dir>/**"] lets the read tool read outside the work folder,
// still never writes there, and secrets stay refused.
func TestHarborReadGlob(t *testing.T) {
	sea := t.TempDir()
	work, other := filepath.Join(sea, "work"), filepath.Join(sea, "other")
	_ = os.MkdirAll(work, 0o755)
	_ = os.MkdirAll(other, 0o755)
	g := oar.Guard{Root: work, Write: []string{work}, Read: globRoots(work, []string{filepath.ToSlash(sea) + "/**"})}
	f := filepath.Join(other, "a.png")
	if _, err := g.Path(f, false); err != nil {
		t.Errorf("read outside refused: %v", err)
	}
	if _, err := g.Path(f, true); err == nil {
		t.Error("write outside allowed")
	}
	if _, err := g.Path(filepath.Join(other, ".env"), false); err == nil {
		t.Error("secret read allowed")
	}
}
