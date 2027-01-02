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

// The person's words by a channel, any channel, in vant's voice reach the laptop's voice and inbox once, also when the
// follow begins again from the start; his console's words there (it writes to both homes itself) do
// not. Older than personWait they start no turn: vant has answered them.
func TestViaWordsReachSiblingOnce(t *testing.T) {
	laptop, vant := twoHarbors(t)
	now := time.Now()
	for _, l := range []struct {
		ago         time.Duration
		about, text string
	}{{personWait + time.Minute, "via phone", "old by phone"}, {personWait - time.Minute, "via other", "late by other"}, {0, "", "by console"}, {0, "via phone", "now by phone"}} {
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
	if len(in) != 2 || !strings.HasPrefix(in[0], "(id ") || !strings.HasSuffix(in[0], ")\ncaptain: late by other") || !strings.HasSuffix(in[1], ")\ncaptain: now by phone") {
		t.Errorf("laptop's inbox: %q", in)
	}
	if q := boxTexts(laptop, "quiet"); len(q) != 1 || !strings.Contains(q[0], "old by phone") {
		t.Errorf("laptop's quiet: %q", q)
	}
	var said []string
	vs, _, _ := msg.ReadVoice(filepath.Join(laptop, "voice.log"), 0)
	for _, v := range vs {
		if !isPerson(v.From) {
			t.Errorf("laptop's voice has %+v", v)
		}
		said = append(said, v.About+": "+v.Text)
	}
	if strings.Join(said, "|") != "via phone: old by phone|via other: late by other|via phone: now by phone" {
		t.Errorf("laptop's voice: %q", said)
	}
}

// laptopHolds has the laptop hold the voice in vant, with an empty mirror there.
func laptopHolds(t *testing.T, vant string) (mirror string) {
	t.Helper()
	old := procs
	t.Cleanup(func() { procs = old })
	proc := filepath.Join(t.TempDir(), "7")
	_ = os.MkdirAll(proc, 0o755)
	_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--by\x00harbor·laptop\x00"), 0o644)
	procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
	mirror = mirrorOf(vant, "harbor·laptop")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	_ = os.WriteFile(mirror, nil, 0o644)
	return mirror
}

// Words by a channel that the sibling with the voice left 5 minutes are answered to the person here; younger
// ones, his console's and answered ones are not.
func TestViaUnansweredSaidHere(t *testing.T) {
	for _, c := range []struct {
		name, about string
		ago         time.Duration
		answered    bool
		want        string
	}{
		{"unanswered", "via other", personWait + time.Minute, false, "said to the captain"},
		{"young", "via other", time.Minute, false, "NOT said to the captain: harbor·laptop holds the voice"},
		{"console", "", personWait + time.Minute, false, "NOT said to the captain: harbor·laptop holds the voice"},
		{"answered", "via other", personWait + time.Minute, true, "NOT sent: harbor·laptop already answered"},
	} {
		_, vant := twoHarbors(t)
		mirror, m := laptopHolds(t, vant), mustRead(t, vant)
		_ = msg.AppendVoice(m.VoiceFile(vant), time.Now().Add(-c.ago), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", About: c.about, Text: "hi"})
		if c.answered {
			_ = msg.AppendVoice(mirror, time.Now().Add(-time.Minute), msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "hello"})
		}
		out, err := newApp(t, "").answer(vant, m, "hello")
		b, _ := os.ReadFile(m.VoiceFile(vant))
		if said := strings.Contains(string(b), "→ captain] hello"); err != nil || !strings.HasPrefix(out, c.want) || said != (c.name == "unanswered") {
			t.Errorf("%s: %q %v; voice %q", c.name, out, err, b)
		}
	}
}

// What vant answered is not answered again by a laptop that comes to the same words late, also where
// voiceBy knows nothing; its news, and his console's words, go to him as ever.
func TestViaLateAnswerStops(t *testing.T) {
	for _, c := range []struct {
		name, about, re string
		lane, answered  bool
		want            string
	}{
		{"late", "via other", "re: 0", false, true, "NOT sent: harbor·vant already answered"},
		{"late, in the lane", "via other", "re: 0", true, true, "NOT sent: harbor·vant already answered"},
		{"first", "via other", "re: 0", false, false, "said to the captain"},
		{"news", "via other", "", false, true, "said to the captain"},
		{"console", "", "re: 0", false, true, "said to the captain"},
	} {
		laptop, _ := twoHarbors(t)
		pushed := pushes(t)
		m, mirror := mustRead(t, laptop), mirrorOf(laptop, "harbor·vant")
		_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
		_ = msg.AppendVoice(m.VoiceFile(laptop), time.Now().Add(-time.Minute), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", About: c.about, Text: "hi"})
		if c.answered {
			_ = msg.AppendVoice(mirror, time.Now(), msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "hello"})
		}
		a := newApp(t, "")
		if a.lane = c.lane; c.lane {
			a.thread = c.re
		} else {
			personRe.Store(c.re)
		}
		out, err := a.answer(laptop, m, "hello")
		personRe.Store("")
		if err != nil || !strings.HasPrefix(out, c.want) {
			t.Errorf("%s: %q %v", c.name, out, err)
		}
		if out == "said to the captain" {
			pushed()
		}
	}
}

// While a push runs, one more waits; a voice-only push beyond that is left, and loses nothing.
func TestPushSkipsWhenOneWaits(t *testing.T) {
	laptop, vant := twoHarbors(t)
	fake, began, free := remote, make(chan struct{}, 9), make(chan struct{})
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		began <- struct{}{}
		<-free
		return fake(ctx, host, args, in, out)
	}
	m, done := mustRead(t, laptop), make(chan struct{}, 2)
	say := func(text string) {
		_ = msg.AppendVoice(m.VoiceFile(laptop), time.Now(), msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: text})
	}
	push := func() { pushMirror(laptop, m, io.Discard, true); done <- struct{}{} }
	say("one")
	go push()
	<-began
	go push()
	for mirrorNext.TryLock() { // until the second waits
		mirrorNext.Unlock()
		time.Sleep(time.Millisecond)
	}
	say("three")
	left := make(chan struct{})
	go func() { pushMirror(laptop, m, io.Discard, true); close(left) }()
	select {
	case <-left:
	case <-time.After(5 * time.Second):
		t.Error("a third push waits too")
	}
	close(free)
	<-done
	<-done
	<-left
	if b, _ := os.ReadFile(mirrorOf(vant, "harbor·laptop")); len(began) != 1 || !strings.Contains(string(b), "three") {
		t.Errorf("%d more pushes; the mirror: %q", len(began), b)
	}
}

// The laptop's answer to words by a channel is in vant's mirror at once, before the turn ends, so
// vant's 5 minute wait ends without a turn.
func TestViaAnswerEndsWait(t *testing.T) {
	laptop, vant := twoHarbors(t)
	mirror := laptopHolds(t, vant)
	_ = msg.AppendVoice(filepath.Join(vant, "voice.log"), time.Now(), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", About: "via phone", Text: "hi"})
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
	fake, began, free := remote, make(chan struct{}, 9), make(chan struct{})
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		began <- struct{}{}
		<-free
		return fake(ctx, host, args, in, out)
	}
	a, pushed, start := newApp(t, ""), pushes(t), time.Now()
	for i := range 2 {
		if out, err := a.answer(laptop, mustRead(t, laptop), fmt.Sprint("hello ", i)); err != nil || out != "said to the captain" {
			t.Fatal(out, err)
		}
		if i == 0 {
			<-began // so the second answer's push waits for it, and is not skipped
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
