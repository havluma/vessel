package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/oar"
)

// A tidewater vessel rests before its next link after liveRestLinks links, or when its last call
// carried more than liveRestTokens (cache read + input); it says so in one line.
func TestLiveTidewaterRests(t *testing.T) {
	big := says("w")
	big.Usage = oar.Usage{In: 100, CacheRead: 1500}
	for _, c := range []struct {
		links, tokens int
		steps         []oar.Response
		want          string
	}{
		{2, 1 << 30, []oar.Response{says("w"), says("w")}, "tidewater rest after 2 links (read 0k)"},
		{100, 1000, []oar.Response{big}, "tidewater rest after 1 links (read 1k)"},
	} {
		dir, _ := selfUp(t)
		run := filepath.Join(dir, "run")
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n"), 0o644)
		oldLinks, oldTokens := liveRestLinks, liveRestTokens
		liveRestLinks, liveRestTokens = c.links, c.tokens
		t.Cleanup(func() { liveRestLinks, liveRestTokens = oldLinks, oldTokens })
		ta := newApp(t, "")
		ta.login(t)
		ta.vars[SeaEnv] = t.TempDir()
		ta.client = &fakeModel{steps: append(c.steps, says("brief"))} // the rest asks the model for its checkpoint
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ended := make(chan int)
		go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
		waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if b, _ := os.ReadFile(filepath.Join(run, "conversation.jsonl")); strings.Contains(string(b), `"ev":"compaction"`) {
				break
			}
		}
		_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
		if code := <-ended; code != 0 {
			t.Fatalf("live ended with %d: %s", code, ta.err.String())
		}
		cancel()
		if !strings.Contains(ta.out.String(), c.want) {
			t.Errorf("links %d, tokens %d: want %q in %q", c.links, c.tokens, c.want, ta.out.String())
		}
	}
}
