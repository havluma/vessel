package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With [tidewater] watch, an idle link whose watched files are as they were before the last empty
// link is skipped (no model call, one log line); a changed file runs the link.
func TestLiveTidewaterSkipsUnchanged(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "notes", "w.md"), []byte("a"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n[tidewater]\nwatch = [\"notes/w.md\", \"journal/*\"]\n"), 0o644)
	oldCap := liveTideCap
	liveTideCap = 300 * time.Millisecond
	t.Cleanup(func() { liveTideCap = oldCap })
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	fm := &fakeModel{}
	for range 20 {
		fm.steps = append(fm.steps, says("·"))
	}
	ta.client = fm
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	calls := func() int { fm.mu.Lock(); defer fm.mu.Unlock(); return len(fm.reqs) }
	waitUntil := func(n int, what string) {
		for deadline := time.Now().Add(10 * time.Second); calls() < n; time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(what)
			}
		}
	}
	waitUntil(1, "no first link")
	time.Sleep(2 * time.Second) // several gaps: all skipped
	if n := calls(); n != 1 {
		t.Errorf("%d model calls with nothing changed, want 1", n)
	}
	_ = os.WriteFile(filepath.Join(dir, "notes", "w.md"), []byte("changed"), 0o644)
	waitUntil(2, "a changed file did not run the link")
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if !strings.Contains(ta.out.String(), "tidewater: skip (inputs unchanged)") {
		t.Errorf("no skip line in the log: %s", ta.out.String())
	}
}
