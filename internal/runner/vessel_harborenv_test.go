package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A harbor vessel that lives gets $VESSEL_HARBOR (its folder) and $VESSEL_SEA (the vessels beside it)
// itself, with nobody setting them (a harbor started by plain ssh on a friend).
func TestLiveHarborGetsItsEnv(t *testing.T) {
	dir, _ := selfUp(t)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"v\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	run := filepath.Join(dir, "run")
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	sea := filepath.Join(filepath.Dir(dir), "vessels")
	if ta.env(HarborEnv) != dir || ta.env(SeaEnv) != sea {
		t.Errorf("env harbor %q sea %q, want %q %q", ta.env(HarborEnv), ta.env(SeaEnv), dir, sea)
	}
	if got := strings.Join(ta.environ, "\n"); !strings.Contains(got, SeaEnv+"="+sea) || !strings.Contains(got, HarborEnv+"="+dir) {
		t.Errorf("environ lacks them: %q", got)
	}
}
