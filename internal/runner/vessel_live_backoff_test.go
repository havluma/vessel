package runner

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/havluma/oar"
)

// stampModel is a fakeModel that notes when each call came.
type stampModel struct {
	fakeModel
	smu sync.Mutex
	at  []time.Time
}

func (s *stampModel) Stream(ctx context.Context, req oar.Request, f func(oar.Delta)) (oar.Response, error) {
	s.smu.Lock()
	s.at = append(s.at, time.Now())
	s.smu.Unlock()
	return s.fakeModel.Stream(ctx, req, f)
}

// An idle tidewater vessel waits g, 2g, 4g ... (capped at liveTideCap) after each empty link ("·"); a link
// with words keeps the gap and naps it (tide links never come back to back); only a message from outside resets it.
func TestLiveTidewaterBackoff(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n"), 0o644)
	oldCap := liveTideCap
	liveTick, liveTideCap = time.Second, 2*time.Second // watching sleeps a second at a time: g is one
	t.Cleanup(func() { liveTideCap = oldCap })
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	sm := &stampModel{fakeModel: fakeModel{steps: []oar.Response{says("·"), says("·"), says("·"), says("·"), says("words"), says("·"), says("·")}}}
	ta.client = sm
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		sm.smu.Lock()
		n := len(sm.at)
		sm.smu.Unlock()
		if n >= 7 {
			break
		}
	}
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	g := liveTick
	lows := []time.Duration{g, 2 * g, liveTideCap, liveTideCap, liveTideCap, liveTideCap}
	if len(sm.at) < 7 {
		t.Fatalf("%d links: %s", len(sm.at), ta.err.String())
	}
	for i, lo := range lows {
		gap, hi := sm.at[i+1].Sub(sm.at[i]), max(lo+g*6/10, g/2)
		if gap < lo || gap > hi {
			t.Errorf("gap after link %d: %v, want %v..%v", i+1, gap, lo, hi)
		}
	}
}

// A failed tide link after empty links built up a gap does not nap that gap: the next comes in liveTick (the ebb).
func TestLiveTidewaterFailAfterGap(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n"), 0o644)
	oldCap := liveTideCap
	liveTick, liveTideCap = time.Second, 2*time.Second // watching sleeps a second at a time: g is one
	t.Cleanup(func() { liveTideCap = oldCap })
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	sm := &stampModel{fakeModel: fakeModel{steps: []oar.Response{says("·"), says("·"), says(""), says("·")}}} // the third fails: no final text
	ta.client = sm
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		sm.smu.Lock()
		n := len(sm.at)
		sm.smu.Unlock()
		if n >= 4 {
			break
		}
	}
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	g := liveTick
	if len(sm.at) < 4 {
		t.Fatalf("%d links: %s", len(sm.at), ta.err.String())
	}
	if gap := sm.at[2].Sub(sm.at[1]); gap < liveTideCap {
		t.Errorf("gap before the failed link: %v, want at least %v", gap, liveTideCap)
	}
	if gap := sm.at[3].Sub(sm.at[2]); gap < g || gap > g*16/10 {
		t.Errorf("next link %v after a failed one, want %v..%v", gap, g, g*16/10)
	}
}
