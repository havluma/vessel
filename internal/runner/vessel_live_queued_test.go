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

// A message that waited in run/inbox lands in run/trace.jsonl as a queued line with Took>0 (ms) before its turn.
func TestLiveTracesQueued(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.MkdirAll(filepath.Join(run, "inbox"), 0o755)
	msg := filepath.Join(run, "inbox", "1.md")
	_ = os.WriteFile(msg, []byte("captain: hello"), 0o644)
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(msg, old, old)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("hi")}}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	var got string
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(got, `"ev":"queued"`) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(run, "trace.jsonl"))
		got = string(b)
	}
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	<-ended
	if !strings.Contains(got, `"ev":"queued","ms":3`) { // an hour is 3,600,000 ms
		t.Errorf("no queued line with the hour's wait in trace.jsonl: %q", got)
	}
}
