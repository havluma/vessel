package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/vessel"
)

// A follower's process holds the voice only while its home beats: with an old beat this home answers
// the captain itself, at once, with no 5 minute wait; with a fresh beat, or none at all (an older
// vessel), the sibling has the voice.
func TestStaleFollowerHoldsNoVoice(t *testing.T) {
	for _, c := range []struct {
		name string
		age  time.Duration // of the beat file (-1: no file)
		held bool
	}{{"stale", 151 * time.Second, false}, {"fresh", 100 * time.Second, true}, {"no beat", -1, true}} {
		t.Run(c.name, func(t *testing.T) {
			_, vant := twoHarbors(t)
			m, a := mustRead(t, vant), newApp(t, "")
			old := procs
			t.Cleanup(func() { procs = old })
			proc := filepath.Join(t.TempDir(), "7")
			_ = os.MkdirAll(proc, 0o755)
			_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--by\x00harbor·laptop\x00"), 0o644)
			procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
			mirror := mirrorOf(vant, "harbor·laptop")
			_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
			_ = os.WriteFile(mirror, nil, 0o644)
			if c.age >= 0 { // what it says is the sibling's clock: not read
				beat, at := filepath.Join(filepath.Dir(mirror), "harbor·laptop.beat"), time.Now().Add(-c.age)
				if err := os.WriteFile(beat, []byte("2001-01-01T00:00:00Z\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(beat, at, at); err != nil {
					t.Fatal(err)
				}
			}
			id := must(appendWords(vant, "words", "hi", ""))
			personFallback(vant, m, takeInbox(filepath.Join(vant, "run", "inbox")), time.Now())
			if n := len(vessel.Waits(vant)); (n == 1) != c.held {
				t.Errorf("%d waits for words %d", n, id)
			}
			out, err := a.answer(vant, m, "hello")
			b, _ := os.ReadFile(m.VoiceFile(vant))
			said, passed := strings.Contains(string(b), "→ captain] hello"), strings.Contains(string(b), "→ harbor-laptop] for captain: hello")
			if err != nil || said == c.held || passed != c.held {
				t.Errorf("%q %v; voice %q", out, err, b)
			}
		})
	}
}

// A home that follows a sibling beats there, under the name its follow gives (--by).
func TestFollowBeats(t *testing.T) {
	laptop, vant := twoHarbors(t)
	_ = os.MkdirAll(filepath.Join(vant, "run", "mirror"), 0o755)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	beat := filepath.Join(vant, "run", "mirror", "harbor·laptop.beat")
	for end := time.Now().Add(5 * time.Second); !exists(beat) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-ended
	b, err := os.ReadFile(beat)
	if at, perr := time.Parse(time.RFC3339, strings.TrimSpace(string(b))); err != nil || perr != nil || time.Since(at) > time.Minute {
		t.Error(fmt.Sprintf("the beat: %q", b), err, perr)
	}
}
