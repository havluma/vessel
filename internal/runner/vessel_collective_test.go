package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// twoHarbors are a laptop harbor that lists vant's as its sibling and vant's, with remote run
// in-process on vant's folder (a fake ssh).
func twoHarbors(t *testing.T) (laptop, vant string) {
	t.Helper()
	root := t.TempDir()
	laptop, vant = filepath.Join(root, "laptop", "harbor"), filepath.Join(root, "vant", "harbor")
	head := "[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"
	for dir, more := range map[string]string{laptop: "[collective]\nas = \"harbor·laptop\"\nsiblings = [\"harbor·vant = vant@vant:" + filepath.ToSlash(vant) + "\"]\n", vant: ""} {
		_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(head+more), 0o644)
	}
	old := remote
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		if host != "vant@vant" {
			t.Errorf("host %q", host)
		}
		return (&app{in: in, out: out, errOut: io.Discard, env: func(string) string { return "" }}).run(ctx, args[0], args[1:])
	}
	t.Cleanup(func() { remote = old })
	oldWrite := remoteWrite
	remoteWrite = func(ctx context.Context, host, path string, b []byte) error {
		if err := os.WriteFile(path+".tmp", b, 0o644); err != nil {
			return err
		}
		return os.Rename(path+".tmp", path)
	}
	t.Cleanup(func() { remoteWrite = oldWrite })
	return laptop, vant
}

func mustRead(t *testing.T, dir string) vessel.Manifest {
	t.Helper()
	m, err := vessel.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func inboxText(t *testing.T, dir string) string {
	t.Helper()
	f := oldest(filepath.Join(dir, "run", "inbox"))
	if f == "" {
		return ""
	}
	b, _ := os.ReadFile(filepath.Join(dir, "run", "inbox", f))
	return string(b)
}

func TestSayToSibling(t *testing.T) {
	laptop, vant := twoHarbors(t)
	if out, err := newApp(t, "").say(laptop, "harbor·vant", "tell", "hello vant"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	if in := inboxText(t, vant); !strings.Contains(in, "from harbor-laptop]") || !strings.Contains(in, "hello vant") || strings.Contains(in, "captain") {
		t.Errorf("vant's inbox: %q", in)
	}
	if b, _ := os.ReadFile(filepath.Join(laptop, "voice.log")); !strings.Contains(string(b), "from harbor → harbor-vant] hello vant") {
		t.Errorf("laptop's voice: %q", b)
	}
}

func TestHearSibling(t *testing.T) {
	laptop, vant := twoHarbors(t)
	if _, err := appendWords(vant, "words", "for vant only", ""); err != nil { // the captain's words to vant stay there
		t.Fatal(err)
	}
	if out, err := newApp(t, "").say(vant, "harbor·laptop", "tell", "hello laptop"); err != nil {
		t.Fatalf("vant says: %q %v", out, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	for end := time.Now().Add(5 * time.Second); inboxText(t, laptop) == "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if in := inboxText(t, laptop); !strings.Contains(in, "from harbor-vant]") || !strings.Contains(in, "hello laptop") || strings.Contains(in, "[harbor] ") {
		t.Errorf("laptop's inbox: %q", in)
	}
	if fs, _ := os.ReadDir(filepath.Join(laptop, "run", "inbox")); len(fs) != 1 {
		t.Errorf("laptop's inbox has %d messages, want 1", len(fs))
	}
	if b, _ := os.ReadFile(filepath.Join(laptop, "run", "sibling-harbor·vant.at")); len(b) == 0 {
		t.Error("no last id kept")
	}
}

// A line another (vant's deckhand) said to me in vant's voice comes from vant with its sender kept.
func TestHearSiblingRelayKeepsSender(t *testing.T) {
	laptop, vant := twoHarbors(t)
	if err := msg.AppendVoice(filepath.Join(vant, "voice.log"), time.Now(), msg.Message{Kind: msg.Tell, From: "scout", To: "harbor·laptop", Text: "relayed word"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	for end := time.Now().Add(5 * time.Second); inboxText(t, laptop) == "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if in := inboxText(t, laptop); !strings.Contains(in, "from harbor-vant]") || !strings.Contains(in, "[scout] relayed word") {
		t.Errorf("laptop's inbox: %q", in)
	}
}

func TestRelayText(t *testing.T) {
	for _, c := range []struct{ from, sib, want string }{
		{"", "harbor·vant", "hi"},
		{"harbor", "harbor·vant", "hi"},
		{"harbor-vant", "harbor·vant", "hi"},
		{"scout", "harbor·vant", "[scout] hi"},
	} {
		if got := relayText(c.from, c.sib, "hi"); got != c.want {
			t.Errorf("relayText(%q, %q) = %q, want %q", c.from, c.sib, got, c.want)
		}
	}
}

// one-home: a sibling's voice lines (its words too) go raw into my run/mirror/<its name>.log,
// never into my voice, nor my inbox: they start no turn.
func TestFollowWritesMirror(t *testing.T) {
	laptop, vant := twoHarbors(t)
	if err := msg.AppendWords(filepath.Join(vant, "voice.log"), time.Now(), "harbor", "turn", "I think vant "); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(laptop, "run", "mirror", "harbor·vant.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	for end := time.Now().Add(3 * time.Second); !exists(mirror) && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if b, _ := os.ReadFile(filepath.Join(vant, "voice.log")); string(b) != readFile(t, mirror) {
		t.Errorf("laptop's mirror is not vant's voice: %q", b)
	}
	if exists(filepath.Join(laptop, "voice.log")) {
		t.Error("vant's words were put in the laptop's voice")
	}
	if fs, _ := os.ReadDir(filepath.Join(laptop, "run", "inbox")); len(fs) != 0 {
		t.Errorf("laptop's inbox has %d messages, want 0 (no turn)", len(fs))
	}
}

// A turn's context has the words lines new in run/mirror/*.log once; a mirror that got smaller
// (its home's voice replaced) is read from its start.
func TestMirrorContextOnceAndShrink(t *testing.T) {
	laptop, _ := twoHarbors(t)
	mirror := filepath.Join(laptop, "run", "mirror", "harbor·vant.log")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "I think vant, a long first thought ")
	_ = msg.AppendVoice(mirror, time.Now(), msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "a tell"})
	_ = msg.AppendWords(filepath.Join(laptop, "voice.log"), time.Now(), "harbor", "turn", "my own words")
	if w := siblingWords(laptop); !strings.Contains(w, "[harbor·vant] I think vant") || strings.Contains(w, "my own") || strings.Contains(w, "a tell") {
		t.Errorf("next turn's context: %q", w)
	}
	if w := siblingWords(laptop); w != "" {
		t.Errorf("seen again: %q", w)
	}
	_ = os.Remove(mirror)
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "anew")
	if w := siblingWords(laptop); !strings.Contains(w, "[harbor·vant] anew") {
		t.Errorf("after a shrink: %q", w)
	}
}

// a relayed thought is cut to its gist: the first paragraph, at most ~300 bytes at a sentence end,
// then where the whole text lies; a short one-paragraph thought stays whole.
func TestSiblingWordsGist(t *testing.T) {
	laptop, _ := twoHarbors(t)
	mirror := filepath.Join(laptop, "run", "mirror", "harbor·vant.log")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	// one thought as the voice log has it: many pieces (each up to a sentence's end, so ending in a
	// space or a line break), 1.5 KB in two paragraphs; no piece is near 300 B.
	for i := 0; i < 15; i++ {
		piece := fmt.Sprintf("Sentence %02d of the first paragraph is about the sea. ", i)
		if i == 14 {
			piece = strings.TrimSpace(piece) + "\n\n"
		}
		_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", piece)
	}
	for i := 0; i < 10; i++ {
		_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", fmt.Sprintf("SECOND paragraph piece %02d goes on and on about boats. ", i))
	}
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "last piece.\n")
	w := siblingWords(laptop)
	if strings.Contains(w, "SECOND") || !strings.Contains(w, "sea. (more: "+mirror+")") || len(w) > 300+len(mirror)+250 || strings.Contains(w, "sea.Sentence") {
		t.Errorf("gist: %q", w)
	}
	// pieces that end without a space or line break are not run together
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "no space.")
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "It's next.")
	if w := siblingWords(laptop); !strings.Contains(w, "no space.\nIt's next.") {
		t.Errorf("pieces joined: %q", w)
	}
	_ = msg.AppendWords(mirror, time.Now(), "harbor", "turn", "short one")
	if w := siblingWords(laptop); !strings.Contains(w, "short one") || strings.Contains(w, "more:") {
		t.Errorf("short kept whole: %q", w)
	}
}

// one-home: at a turn's end the sibling's run/mirror/<my name>.log is my whole voice; its voice
// and its inbox stay as they were.
func TestTurnEndMirrorsVoice(t *testing.T) {
	laptop, vant := twoHarbors(t)
	_ = msg.AppendWords(filepath.Join(vant, "voice.log"), time.Now(), "harbor", "turn", "vant's own")
	before := must(os.ReadFile(filepath.Join(vant, "voice.log")))
	folder := filepath.Join(t.TempDir(), "turn")
	if err := vessel.WriteTurn(folder, vessel.Turn{Prompt: "hi", Dir: laptop, Conversation: filepath.Join(t.TempDir(), "talk"+oar.Ext)}); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{says("I think of the sea.")}}
	ta.client = streaming{ta.client.(*fakeModel)}
	if code := ta.main(context.Background(), []string{"run", "--turn", folder, laptop}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	if b, _ := os.ReadFile(filepath.Join(vant, "voice.log")); string(b) != string(before) {
		t.Errorf("vant's voice changed: %q", b)
	}
	mine := must(os.ReadFile(filepath.Join(laptop, "voice.log")))
	if b, _ := os.ReadFile(filepath.Join(vant, "run", "mirror", "harbor·laptop.log")); !strings.Contains(string(mine), "I think of the sea.") || string(b) != string(mine) {
		t.Errorf("vant's mirror of the laptop: %q, the laptop's voice %q", b, mine)
	}
	if fs, _ := os.ReadDir(filepath.Join(vant, "run", "inbox")); len(fs) != 0 {
		t.Errorf("vant's inbox has %d messages, want 0 (no turn)", len(fs))
	}
}

// seaview: at a turn's end the sibling's run/mirror/sea-<my name>.json holds my maren list
// --json, with the time it was written.
func TestTurnEndMirrorsSea(t *testing.T) {
	laptop, vant := twoHarbors(t)
	oldList := marenList
	marenList = func(context.Context) ([]byte, error) { return []byte(`[{"name":"seaview-2"}]`), nil }
	t.Cleanup(func() { marenList = oldList })
	folder := filepath.Join(t.TempDir(), "turn")
	if err := vessel.WriteTurn(folder, vessel.Turn{Prompt: "hi", Dir: laptop, Conversation: filepath.Join(t.TempDir(), "talk"+oar.Ext)}); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	ta.client = streaming{&fakeModel{steps: []oar.Response{says("done")}}}
	if code := ta.main(context.Background(), []string{"run", "--turn", folder, laptop}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	var got struct {
		Written time.Time
		Sea     []struct{ Name string }
	}
	b, _ := os.ReadFile(filepath.Join(vant, "run", "mirror", "sea-harbor·laptop.json"))
	if err := json.Unmarshal(b, &got); err != nil || len(got.Sea) != 1 || got.Sea[0].Name != "seaview-2" || time.Since(got.Written) > time.Minute {
		t.Errorf("vant's sea of the laptop: %q (%v)", b, err)
	}
}

// quiet tells: a sibling's tell that says no act is needed starts no turn (no inbox message) and is
// shown at the start of the next turn; a normal tell still lands in the inbox.
func TestQuietTellStartsNoTurn(t *testing.T) {
	laptop, vant := twoHarbors(t)
	ta := newApp(t, "")
	for _, text := range []string{"v→l ✓ synced. do: none", "✓", "wake up: please check the tide"} {
		if out, err := ta.say(vant, "harbor·laptop", "tell", text); err != nil {
			t.Fatalf("%q %v", out, err)
		}
	}
	mirror := filepath.Join(laptop, "run", "mirror", "harbor·vant.log")
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if b, _ := os.ReadFile(mirror); strings.Contains(string(b), "please check") {
			break
		}
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if fs, _ := os.ReadDir(filepath.Join(laptop, "run", "inbox")); len(fs) != 1 || !strings.Contains(inboxText(t, laptop), "please check") {
		t.Errorf("laptop's inbox has %d messages, want only the normal tell", len(fs))
	}
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	fm := &fakeModel{steps: []oar.Response{says("ok")}}
	ta.client = fm
	ta.ownTurn(context.Background(), laptop)
	if b, _ := json.Marshal(fm.reqs[0].Messages); !strings.Contains(string(b), "please check") || !strings.Contains(string(b), "synced. do: none") || !strings.Contains(string(b), "✓") {
		t.Errorf("the next turn's prompt lacks the quiet tells: %s", b)
	}
}

// The quiet rule is strict: only a tiny tell, or one whose last slot is the do:-/do: none, is quiet.
func TestQuietTellRule(t *testing.T) {
	for _, c := range []struct {
		text  string
		kind  msg.Kind
		quiet bool
	}{
		{"lv✓ s3 live|...|do:v:s10c 10 min now; ... q1: this tell ends do:- next|@r7/stream10.md", msg.Tell, false},
		{"lv✓ q1 probe|do:-", msg.Tell, true},
		{"✓", msg.Tell, true},
		{"v→l ✓ done; do: none", msg.Tell, true},
		{"x|do:v:run|@p", msg.Tell, false},
		{"a|b|DO: -  ", msg.Tell, true},
		{"synced, no act needed", msg.Tell, false},
		{"q? do:-", msg.Ask, false},
	} {
		dir := t.TempDir()
		if err := deliver(dir, "harbor·vant", c.kind, c.text); err != nil {
			t.Fatal(err)
		}
		box := "inbox"
		if c.quiet {
			box = "quiet"
		}
		if fs, _ := os.ReadDir(filepath.Join(dir, "run", box)); len(fs) != 1 {
			t.Errorf("%q: want it in %s", c.text, box)
		}
	}
}

// streaming is a fake model that streams its text as it says it.
type streaming struct{ *fakeModel }

func (s streaming) Stream(ctx context.Context, req oar.Request, on func(oar.Delta)) (oar.Response, error) {
	r, err := s.fakeModel.Stream(ctx, req, on)
	for _, b := range r.Message.Content {
		on(oar.Delta{Text: b.Text})
	}
	return r, err
}

// A sibling whose vessel refuses the follow (an older one: its usage text on the pty) keeps the
// last id: once it follows again, what was delivered is not delivered again.
func TestSiblingRefusalKeepsLastID(t *testing.T) {
	laptop, vant := twoHarbors(t)
	if _, err := newApp(t, "").say(vant, "harbor·laptop", "tell", "hello laptop"); err != nil {
		t.Fatal(err)
	}
	s := siblings(mustRead(t, laptop))[0]
	followOnce := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_ = followSibling(ctx, laptop, "harbor·laptop", s)
	}
	followOnce()
	inbox := filepath.Join(laptop, "run", "inbox")
	for _, f := range must(os.ReadDir(inbox)) {
		_ = os.Remove(filepath.Join(inbox, f.Name()))
	}
	fake := remote
	remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
		_, _ = io.WriteString(out, "flag provided but not defined: -by\r\nUsage of vessel follow:\r\n  -after int\r\n  These run on the oar\r\n")
		return errors.New("exit status 2")
	}
	followOnce()
	remote = fake
	followOnce()
	if fs, _ := os.ReadDir(inbox); len(fs) != 0 {
		t.Errorf("delivered again: %d messages", len(fs))
	}
}

// A beat that failed comes again after beatRetry, not a minute later, and one that hangs holds up neither the
// follow nor its end.
func TestBeatRepeats(t *testing.T) {
	laptop, vant := twoHarbors(t)
	old := beatRetry
	beatRetry = 20 * time.Millisecond
	t.Cleanup(func() { beatRetry = old })
	beats, hangs := make(chan string, 9), make(chan struct{})
	n := 0
	remoteWrite = func(ctx context.Context, host, path string, b []byte) error {
		if n++; n < 3 {
			beats <- path
			return errors.New("no link")
		}
		close(hangs)
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	select {
	case <-hangs:
	case <-time.After(5 * time.Second):
		t.Fatalf("%d beats", len(beats))
	}
	if p := <-beats; p != filepath.ToSlash(vant)+"/run/mirror/harbor·laptop.beat" {
		t.Errorf("beat at %q", p)
	}
	if out, err := newApp(t, "").say(vant, "harbor·laptop", "tell", "hello laptop"); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	for end := time.Now().Add(5 * time.Second); inboxText(t, laptop) == "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if in := inboxText(t, laptop); !strings.Contains(in, "hello laptop") {
		t.Errorf("laptop's inbox while a beat hangs: %q", in)
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("a hanging beat holds the follow's end")
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// The answer act of a home without the voice (the laptop's live process follows it) is a tell
// to that sibling, "for captain: ...", and its result says so; with no such follow it reaches the captain.
func TestAnswerWithoutVoice(t *testing.T) {
	_, vant := twoHarbors(t)
	m, a := mustRead(t, vant), newApp(t, "")
	old := procs
	t.Cleanup(func() { procs = old })
	proc := filepath.Join(t.TempDir(), "7")
	_ = os.MkdirAll(proc, 0o755)
	_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--after\x00-1\x00--by\x00harbor·laptop\x00"), 0o644)
	procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
	out, err := a.answer(vant, m, "hi")
	b, _ := os.ReadFile(m.VoiceFile(vant))
	if err != nil || !strings.Contains(out, "NOT said to the captain: harbor·laptop holds the voice") || strings.Contains(string(b), "→ captain") ||
		!strings.Contains(string(b), "from harbor → harbor-laptop] for captain: hi") {
		t.Fatalf("%q %v; voice %q", out, err, b)
	}
	_ = os.Remove(filepath.Join(proc, "cmdline"))
	if out, err = a.answer(vant, m, "hello"); err != nil || out != "said to the captain" {
		t.Fatalf("with the voice: %q %v", out, err)
	}
}

// The answer act of a home without the voice sends nothing when the sibling's mirror already has a
// tell to the captain after his latest line here, and says why.
func TestAnswerAlreadyAnswered(t *testing.T) {
	_, vant := twoHarbors(t)
	m, a := mustRead(t, vant), newApp(t, "")
	old := procs
	t.Cleanup(func() { procs = old })
	proc := filepath.Join(t.TempDir(), "7")
	_ = os.MkdirAll(proc, 0o755)
	_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--by\x00harbor·laptop\x00"), 0o644)
	procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
	came, told := time.Now().Add(-10*time.Second).Truncate(time.Second), time.Now().Add(-5*time.Second).Truncate(time.Second)
	_ = msg.AppendVoice(m.VoiceFile(vant), came, msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", Text: "hi"})
	mirror := mirrorOf(vant, "harbor·laptop")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	_ = msg.AppendVoice(mirror, told, msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "hello"})
	out, err := a.answer(vant, m, "hi again")
	want := "NOT sent: harbor·laptop already answered the captain at " + told.Format("15:04:05") + " (after his line at " + came.Format("15:04:05") + "); if you add something new, say it as a tell to harbor·laptop"
	if b, _ := os.ReadFile(m.VoiceFile(vant)); err != nil || out != want || strings.Contains(string(b), "for captain") {
		t.Fatalf("%q %v; voice %q", out, err, b)
	}
}

// A sibling's "for captain: ..." that comes after I told the captain since his latest line is still delivered,
// marked late.
func TestHearSiblingLateForPerson(t *testing.T) {
	laptop, vant := twoHarbors(t)
	voice := mustRead(t, laptop).VoiceFile(laptop)
	told := time.Now().Add(-5 * time.Second).Truncate(time.Second)
	_ = msg.AppendVoice(voice, told.Add(-5*time.Second), msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", Text: "hi"})
	_ = msg.AppendVoice(voice, told, msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "hello"})
	if err := msg.AppendVoice(filepath.Join(vant, "voice.log"), time.Now(), msg.Message{Kind: msg.Tell, From: "harbor", To: "harbor·laptop", Text: "for captain: hello too"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = followSibling(ctx, laptop, "harbor·laptop", siblings(mustRead(t, laptop))[0]) }()
	for end := time.Now().Add(5 * time.Second); inboxText(t, laptop) == "" && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	time.Sleep(50 * time.Millisecond)
	if in := inboxText(t, laptop); !strings.Contains(in, "late, the captain already answered at "+told.Format("15:04:05")+": for captain: hello too") {
		t.Errorf("laptop's inbox: %q", in)
	}
}

// In the home without the voice, the captain's words arm a 5 min wait: it ends silently (a quiet line)
// when the sibling's mirror has a tell to the captain at or after his words came, else it fires a turn;
// a tell from before they came does not count.
func TestPersonFallback(t *testing.T) {
	for _, c := range []struct {
		name  string
		after time.Duration // the mirror's tell to the captain, after his words came (0: none)
		fires bool
	}{{"answered", 30 * time.Second, false}, {"unanswered", 0, true}, {"earlier", -time.Minute, true}} {
		t.Run(c.name, func(t *testing.T) {
			_, vant := twoHarbors(t)
			m, a := mustRead(t, vant), newApp(t, "")
			old := procs
			t.Cleanup(func() { procs = old })
			proc := filepath.Join(t.TempDir(), "7")
			_ = os.MkdirAll(proc, 0o755)
			_ = os.WriteFile(filepath.Join(proc, "cmdline"), []byte("vessel\x00follow\x00"+vant+"\x00--by\x00harbor·laptop\x00"), 0o644)
			procs = filepath.Join(filepath.Dir(proc), "*", "cmdline")
			id := must(appendWords(vant, "words", "hi", ""))
			prompt := takeInbox(filepath.Join(vant, "run", "inbox"))
			came := arrival(vant, m, fmt.Sprint(id), time.Time{})
			mirror := filepath.Join(vant, "run", "mirror", "harbor·laptop.log")
			_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
			_ = os.WriteFile(mirror, nil, 0o644)
			if came.IsZero() || personFallback(vant, m, prompt, time.Now()) != "" || len(vessel.Waits(vant)) != 1 {
				t.Fatalf("no wait armed (came %v): %+v", came, vessel.Waits(vant))
			}
			if c.after != 0 {
				_ = os.WriteFile(mirror, []byte(msg.FormatVoice(came.Add(c.after), msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", About: "re: 3193403", Text: "hello"})+"\n"), 0o644)
			}
			a.fireWaits(vant, time.Now().Add(6*time.Minute))
			in, quiet := inboxText(t, vant), quietTells(vant)
			want := fmt.Sprintf("captain %d unanswered by harbor·laptop after 5 min: answer him now (answer tool)", id)
			if c.fires != strings.Contains(in, want) || c.fires == strings.Contains(quiet, fmt.Sprintf("captain %d: answered by harbor·laptop at %s", id, came.Add(c.after).Format("15:04:05"))) || len(vessel.Waits(vant)) != 0 {
				t.Fatalf("inbox %q quiet %q waits %+v", in, quiet, vessel.Waits(vant))
			}
			if shown := personFallback(vant, m, prompt, time.Now()); !c.fires && (!strings.Contains(shown, "answered by harbor·laptop") || len(vessel.Waits(vant)) != 0) {
				t.Fatalf("a turn after the answer: %q, waits %+v", shown, vessel.Waits(vant))
			}
		})
	}
}

// The new person role value reads like the old one: a tell to "captain" in a mirror is an answer,
// a line from "captain" in the voice is the person's.
func TestCaptainReadsAsPerson(t *testing.T) {
	dir := t.TempDir()
	at := time.Now().Truncate(time.Second)
	mirror := filepath.Join(dir, "mirror.log")
	if err := msg.AppendVoice(mirror, at, msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	if got := answeredAt(mirror, at.Add(-time.Second)); !got.Equal(at) {
		t.Errorf("answeredAt with To captain = %v, want %v", got, at)
	}
	voice := filepath.Join(dir, "voice.log")
	if err := msg.AppendVoice(voice, at, msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	if got := lastPerson(voice, at.Add(time.Second)); !got.Equal(at) {
		t.Errorf("lastPerson with From captain = %v, want %v", got, at)
	}
}
