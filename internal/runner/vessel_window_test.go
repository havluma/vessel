package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// lockedBuf is a buffer follow writes to while the test reads it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// The captain's words: in the harbor's inbox with their id and in its voice at that id; the harbor's
// answer says re: <id>; follow shows it, and a follow begun again after the last id it showed
// shows nothing twice and misses nothing.
func TestAppendAnswerFollow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[allowed]\nacts = [\"answer\"]\n"), 0o644)
	m, _ := vessel.Read(dir)
	voice := m.VoiceFile(dir)
	_ = msg.AppendVoice(voice, time.Now(), msg.Message{Kind: msg.Made, From: "harbor", Text: "before"})
	ta := newApp(t, "how is the tide?\n")
	if code := ta.main(context.Background(), []string{"append", dir, "words", "--file", "-"}); code != 0 {
		t.Fatalf("append: %d %s", code, ta.err.String())
	}
	id := strings.TrimSpace(ta.out.String())
	inbox := takeInbox(filepath.Join(dir, "run", "inbox"))
	if inbox != "(id "+id+")\ncaptain: how is the tide?" || strings.Join(personIDs("captain", inbox), ",") != id {
		t.Fatalf("inbox: %q (id %s)", inbox, id)
	}
	b, _ := os.ReadFile(voice)
	var off int
	fmt.Sscan(id, &off)
	if !strings.HasPrefix(string(b[off:]), time.Now().Format("2006-01-02")) || !strings.Contains(string(b[off:]), "[tell from captain → harbor] how is the tide?") {
		t.Fatalf("voice at %d: %q", off, b[off:])
	}

	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{calls("a1", "answer", map[string]string{"text": "Quiet."}), says("")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), inbox)
	ta.ownTurn(context.Background(), dir)
	if tu, err := vessel.ReadTurn(filepath.Join(dir, "run", "turn")); err != nil || tu.Words != "turn · re: "+id {
		t.Fatalf("the turn's words are not about the captain's id: %q %v", tu.Words, err)
	}

	ctx, stop := context.WithCancel(context.Background())
	var out lockedBuf
	go func() { _ = follow(ctx, voice, -1, 0, &out, 10*time.Millisecond) }()
	waitFor(t, &out, "re: "+id)
	stop()
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], id+" ") || !strings.Contains(lines[2], "[tell from harbor → captain · re: "+id+"] Quiet.") {
		t.Fatalf("follow: %q", lines)
	}
	lastID, _, _ := strings.Cut(lines[2], " ")

	// killed after the first two lines; one more comes while none follows
	var lid int64
	fmt.Sscan(strings.Fields(lines[1])[0], &lid)
	_ = msg.AppendVoice(voice, time.Now(), msg.Message{Kind: msg.Made, From: "harbor", Text: "later"})
	ctx, stop = context.WithCancel(context.Background())
	defer stop()
	var again lockedBuf
	go func() { _ = follow(ctx, voice, lid, 0, &again, 10*time.Millisecond) }()
	waitFor(t, &again, "later")
	got := strings.Split(strings.TrimSpace(again.String()), "\n")
	if len(got) != 2 || !strings.HasPrefix(got[0], lastID+" ") || !strings.HasSuffix(got[1], "later") {
		t.Fatalf("follow --after %d: %q", lid, got)
	}
	_ = msg.AppendVoice(voice, time.Now(), msg.Message{Kind: msg.Made, From: "harbor", Text: "news"})
	waitFor(t, &again, "news")

	// --last counts messages, not words pieces
	_ = msg.AppendWords(voice, time.Now(), "harbor", "turn", "piece\n")
	b, _ = os.ReadFile(voice)
	if p := lastMessages(b, 1); !strings.Contains(string(b[p:]), "news") || strings.Contains(string(b[p:]), "later") {
		t.Fatalf("last 1: %q", b[p:])
	}
}

func waitFor(t *testing.T, b *lockedBuf, s string) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !strings.Contains(b.String(), s); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("no %q in %q", s, b.String())
		}
	}
}

// The captain's words that come while a harbor turn runs (lost answer 369495, 25 Nov): the turn's
// answer after it carries their id, not the id the turn began with, and so do its words.
func TestMidTurnPersonWordsCarryTheirID(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n"), 0o644)
	m, _ := vessel.Read(dir)
	personRe.Store("re: 100") // the turn began with the captain's words 100
	defer personRe.Store("")
	var about atomic.Value
	about.Store("turn · re: 100")
	inbox := filepath.Join(dir, "run", "inbox")
	_ = addInbox(inbox, "(id 200)\ncaptain: and the carrier?")
	add, done := make(chan oar.Added), make(chan struct{})
	defer close(done)
	go watchTurn("", inbox, add, func() {}, done, heardPerson(vessel.Turn{Words: "turn · re: 100"}, "captain", &about))
	<-add
	for end := time.Now().Add(time.Second); about.Load() != "turn · re: 200" && time.Now().Before(end); {
		time.Sleep(time.Millisecond) // heard just after the turn took it
	}
	if got := about.Load(); got != "turn · re: 200" {
		t.Errorf("words about %q", got)
	}
	_ = toPerson(dir, m, "The carrier goes first.")
	b, _ := os.ReadFile(m.VoiceFile(dir))
	if !strings.Contains(string(b), "[tell from harbor → captain · re: 200] The carrier goes first.") {
		t.Fatalf("voice: %q", b)
	}
}

// laneModel holds the main turn's calls until release; the captain's words (id 7) are answered at once.
type laneModel struct {
	started, release chan struct{}
	once             sync.Once
}

func (l *laneModel) Stream(ctx context.Context, req oar.Request, _ func(oar.Delta)) (oar.Response, error) {
	b, _ := json.Marshal(req.Messages)
	switch s := string(b); {
	case strings.Contains(s, "lane answer"):
		return says("answered"), nil
	case strings.Contains(s, "(id 7)"):
		return calls("a1", "answer", map[string]string{"text": "lane answer"}), nil
	}
	l.once.Do(func() { close(l.started) })
	select {
	case <-l.release:
	case <-ctx.Done():
	}
	return says("main done"), nil
}

// The first answer to the captain's words writes ev=captainwait to trace.jsonl, its ms from his inbox file's
// time to the answer; a second answer in the same turn writes none.
func TestPersonWaitTrace(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	inbox := filepath.Join(dir, "run", "inbox")
	_ = os.MkdirAll(inbox, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[allowed]\nacts = [\"answer\"]\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{
		calls("a1", "answer", map[string]string{"text": "first"}),
		calls("a2", "answer", map[string]string{"text": "second"}),
		says("done"),
	}}
	_ = addInbox(inbox, "(id 9)\ncaptain: how long?")
	ents, _ := os.ReadDir(inbox)
	back := time.Now().Add(-2500 * time.Millisecond)
	for _, e := range ents {
		_ = os.Chtimes(filepath.Join(inbox, e.Name()), back, back)
	}
	ta.ownTurn(context.Background(), dir)
	b, _ := os.ReadFile(filepath.Join(dir, "run", "trace.jsonl"))
	var waits []int64
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var tr struct {
			Ev string `json:"ev"`
			Ms int64  `json:"ms"`
		}
		if json.Unmarshal([]byte(l), &tr) == nil && tr.Ev == "captainwait" {
			waits = append(waits, tr.Ms)
		}
	}
	if len(waits) != 1 || waits[0] < 2000 {
		t.Fatalf("captainwait lines (ms): %v, want one >= 2000; trace:\n%s", waits, b)
	}
}

// The captain's words that come while a harbor's main turn is held busy start a turn of their own at once
// (the person lane): on run/captain.jsonl, not run/conversation.jsonl, and leave a digest in the main inbox.
func TestPersonLaneWhileBusy(t *testing.T) {
	defer func(p time.Duration) { turnPoll = p }(turnPoll)
	turnPoll = 20 * time.Millisecond
	dir := filepath.Join(t.TempDir(), "harbor")
	run, inbox := filepath.Join(dir, "run"), filepath.Join(dir, "run", "inbox")
	_ = os.MkdirAll(inbox, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[allowed]\nacts = [\"answer\"]\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	lm := &laneModel{started: make(chan struct{}), release: make(chan struct{})}
	ta.client = lm
	_ = addInbox(inbox, "main work")
	ended := make(chan bool, 1)
	go func() { ended <- ta.ownTurn(context.Background(), dir) }()
	select {
	case <-lm.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the main turn did not start")
	}
	_ = addInbox(inbox, "(id 7)\ncaptain: hello lane")
	var digest string
	for end := time.Now().Add(5 * time.Second); digest == ""; time.Sleep(20 * time.Millisecond) {
		ents, _ := os.ReadDir(inbox)
		for _, e := range ents {
			if b, _ := os.ReadFile(filepath.Join(inbox, e.Name())); strings.HasPrefix(string(b), "[captain lane]") {
				digest = string(b)
			}
		}
		if digest == "" && time.Now().After(end) {
			close(lm.release)
			ents, _ := os.ReadDir(run)
			t.Fatalf("no person-lane digest in the inbox while the main turn is busy: his words waited behind it (run: %v; %s)", ents, ta.err.String())
		}
	}
	if !strings.Contains(digest, "the captain said: hello lane") || !strings.Contains(digest, "lane answer") {
		t.Errorf("digest: %q", digest)
	}
	if b, _ := os.ReadFile(filepath.Join(run, "captain.jsonl")); !strings.Contains(string(b), "(id 7)") {
		t.Errorf("captain.jsonl has not the captain's words: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(run, "trace.jsonl")); strings.Count(string(b), `"ev":"captainwait.lane"`) != 1 || strings.Contains(string(b), `"ev":"captainwait"`) {
		t.Errorf("the lane's answer left not one captainwait.lane (and no main captainwait): %s", b)
	}
	close(lm.release)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the main turn did not end")
	}
	if b, _ := os.ReadFile(filepath.Join(run, "conversation.jsonl")); !strings.Contains(string(b), "main work") || strings.Contains(string(b), "(id 7)") {
		t.Errorf("conversation.jsonl: %q", b)
	}
}

// A person-lane turn starts with a now-state block (the harbor's live deckhands and its marks) before
// the captain's words, so it does not ask again for what runs; the digest still holds his words alone.
func TestPersonLaneNowState(t *testing.T) {
	root := t.TempDir()
	dir, kid := filepath.Join(root, "harbor"), filepath.Join(root, "vessels", "isle7", "run")
	inbox := filepath.Join(dir, "run", "inbox")
	_ = os.MkdirAll(inbox, 0o755)
	_ = os.MkdirAll(kid, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[content]\nmarks = \"harbor.keep.json\"\n[allowed]\nacts = [\"answer\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "harbor.keep.json"), []byte(`{"next":2,"marks":[{"id":"k1","kind":"open","text":"isle7 builds the bridge; captain: said yes","at":"2026-12-05T10:00:00Z"}]}`), 0o644)
	_ = os.WriteFile(filepath.Join(kid, "parent"), []byte("harbor\n"), 0o644)
	_ = os.WriteFile(filepath.Join(kid, LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: this test
	_ = os.WriteFile(filepath.Join(kid, "chainline"), []byte("s3\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	fm := &fakeModel{}
	ta.client = fm
	m, err := vessel.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(dir, "run", "captain", "m1")
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	_ = os.WriteFile(f, []byte("(id 9)\ncaptain: is the bridge going?"), 0o644)
	ta.laneTurn(context.Background(), dir, m, f)
	if len(fm.reqs) == 0 {
		t.Fatalf("no model call: %s", ta.err.String())
	}
	b, _ := json.Marshal(fm.reqs[0].Messages)
	var first string // the text of the first message: what the lane gave the oar
	for _, blk := range fm.reqs[0].Messages[0].Content {
		first += blk.Text
	}
	for _, want := range []string{"now (live state at this lane turn", "running deckhands: isle7 — s3", "- [open] isle7 builds the bridge; captain: said yes", "(id 9)\ncaptain: is the bridge going?"} {
		if !strings.Contains(first, want) {
			t.Errorf("oar input lacks %q: %s", want, b)
		}
	}
	if i, j := strings.Index(first, "now ("), strings.Index(first, "(id 9)"); i < 0 || j < i {
		t.Errorf("the now block is not before the captain's words: %q", first)
	}
	digest := takeInbox(inbox)
	if !strings.Contains(digest, "the captain said: is the bridge going?") || strings.Contains(digest, "said yes") || strings.Contains(digest, "now (") {
		t.Errorf("digest: %q, want the captain's words alone", digest)
	}
}

// TestVoiceWritesCaptain: the person's words (window path) and the words to him (harbor path)
// carry the role "captain" in the voice, not the legacy role.
func TestVoiceWritesCaptain(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n"), 0o644)
	if _, err := appendWords(dir, "words", "ahoy", ""); err != nil {
		t.Fatal(err)
	}
	m, _ := vessel.Read(dir)
	if err := toPerson(dir, m, "aye", "1"); err != nil {
		t.Fatal(err)
	}
	vs, _, _ := msg.ReadVoice(m.VoiceFile(dir), 0)
	if len(vs) != 2 || vs[0].From != "captain" || vs[0].To != "harbor" || vs[1].From != "harbor" || vs[1].To != "captain" {
		t.Fatalf("voice: %+v, want from captain and to captain", vs)
	}
}
