package runner

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

// followFor follows vant's voice in the laptop's harbor until ok (5 s at most) and a moment more.
func followFor(t *testing.T, laptop string, ok func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0])
	}()
	for end := time.Now().Add(5 * time.Second); !ok() && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-ended
}

func boxTexts(dir, box string) (texts []string) {
	fs, _ := os.ReadDir(filepath.Join(dir, "run", box))
	for _, f := range fs {
		b, _ := os.ReadFile(filepath.Join(dir, "run", box, f.Name()))
		texts = append(texts, string(b))
	}
	return texts
}

// The person's words by phone in vant's voice reach the laptop's voice and inbox once, also when the
// follow begins again from the start; his console's words there (it writes to both homes itself) do
// not. Older than personWait they start no turn: vant has answered them.
func TestPhoneWordsReachSiblingOnce(t *testing.T) {
	laptop, vant := twoHarbors(t)
	now := time.Now()
	for _, l := range []struct {
		ago         time.Duration
		about, text string
	}{{personWait + time.Minute, "phone", "old by phone"}, {personWait - time.Minute, "phone", "late by phone"}, {0, "", "by console"}, {0, "phone", "now by phone"}} {
		if err := msg.AppendVoice(filepath.Join(vant, "voice.log"), now.Add(-l.ago), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", About: l.about, Text: l.text}); err != nil {
			t.Fatal(err)
		}
	}
	mirror := filepath.Join(laptop, "run", "mirror", "harbor·vant.log")
	for range 2 {
		_ = os.Remove(mirror)
		_ = os.Remove(filepath.Join(laptop, "run", "sibling-harbor·vant.at")) // the last id is lost
		followFor(t, laptop, func() bool { b, _ := os.ReadFile(mirror); return strings.Contains(string(b), "now by phone") })
	}
	in := boxTexts(laptop, "inbox")
	if len(in) != 2 || !strings.HasPrefix(in[0], "(id ") || !strings.HasSuffix(in[0], ")\ncaptain: late by phone") || !strings.HasSuffix(in[1], ")\ncaptain: now by phone") {
		t.Errorf("laptop's inbox: %q", in)
	}
	if q := boxTexts(laptop, "quiet"); len(q) != 1 || !strings.Contains(q[0], "old by phone") {
		t.Errorf("laptop's quiet: %q", q)
	}
	var said []string
	vs, _, _ := msg.ReadVoice(filepath.Join(laptop, "voice.log"), 0)
	for _, v := range vs {
		if !isPerson(v.From) || v.About != "phone" {
			t.Errorf("laptop's voice has %+v", v)
		}
		said = append(said, v.Text)
	}
	if strings.Join(said, "|") != "old by phone|late by phone|now by phone" {
		t.Errorf("laptop's voice: %q", said)
	}
}

// The laptop's answer to words by phone is in vant's mirror at once, before the turn ends, so
// vant's 5 minute wait ends without a turn.
func TestPhoneAnswerEndsWait(t *testing.T) {
	laptop, vant := twoHarbors(t)
	old := procs
	t.Cleanup(func() { procs = old })
	proc := filepath.Join(t.TempDir(), "7")
	_ = os.MkdirAll(proc, 0o755)
	_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--by\x00harbor·laptop\x00"), 0o644)
	procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
	mirror := mirrorOf(vant, "harbor·laptop")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	_ = os.WriteFile(mirror, nil, 0o644)
	_ = msg.AppendVoice(filepath.Join(vant, "voice.log"), time.Now(), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", About: "phone", Text: "hi"})
	if personFallback(vant, mustRead(t, vant), "(id 0)\ncaptain: hi", time.Now()); len(vessel.Waits(vant)) != 1 {
		t.Fatalf("no wait armed: %+v", vessel.Waits(vant))
	}
	followFor(t, laptop, func() bool { return inboxText(t, laptop) != "" })
	if in := inboxText(t, laptop); !strings.HasSuffix(in, "captain: hi") {
		t.Fatalf("laptop's inbox: %q", in)
	}
	a, pushed := newApp(t, ""), pushes(t)
	if out, err := a.answer(laptop, mustRead(t, laptop), "hello"); err != nil {
		t.Fatal(out, err)
	}
	pushed()
	if b, _ := os.ReadFile(mirror); !strings.Contains(string(b), "→ captain] hello") {
		t.Fatalf("the mirror: %q", b)
	}
	a.fireWaits(vant, time.Now().Add(6*time.Minute))
	if q := quietTells(vant); inboxText(t, vant) != "" || !strings.Contains(q, "captain 0: answered by harbor·laptop") || len(vessel.Waits(vant)) != 0 {
		t.Errorf("vant's inbox %q quiet %q waits %+v", inboxText(t, vant), q, vessel.Waits(vant))
	}
}

// An answer to the person is pushed to the sibling's mirror at once; a sibling that hangs holds up
// no answer.
func TestAnswerMirrorsAtOnce(t *testing.T) {
	laptop, vant := twoHarbors(t)
	fake, free := remote, make(chan struct{})
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		<-free
		return fake(ctx, host, args, in, out)
	}
	a, pushed, start := newApp(t, ""), pushes(t), time.Now()
	for i := range 2 {
		if out, err := a.answer(laptop, mustRead(t, laptop), fmt.Sprint("hello ", i)); err != nil || out != "said to the captain" {
			t.Fatal(out, err)
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the answers took %v", took)
	}
	close(free)
	pushed()
	pushed()
	if b, _ := os.ReadFile(mirrorOf(vant, "harbor·laptop")); !strings.Contains(string(b), "hello 1") {
		t.Errorf("the mirror: %q", b)
	}
}

// pushes counts the voices pushed to a sibling from now on: next waits for one more (5 s at most).
func pushes(t *testing.T) (next func()) {
	done, fake := make(chan struct{}, 9), remote
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		err := fake(ctx, host, args, in, out)
		if args[0] == "mirror" {
			done <- struct{}{}
		}
		return err
	}
	return func() {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("no voice was pushed to the sibling")
		}
	}
}
