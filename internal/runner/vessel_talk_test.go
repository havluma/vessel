package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
)

// talkHarbor is a harbor folder whose person is Ada.
func talkHarbor(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "run", "mirror"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\nperson = \"Ada\"\n"), 0o644)
	return dir
}

func talkOf(t *testing.T, dir string) *talk {
	return newTalk(dir, mustRead(t, dir).VoiceFile(dir))
}

// talkTexts are the texts since gives a reader at at, and every place it gave.
func talkTexts(p *talk, at *talkPlace) (texts, places []string) {
	for _, l := range p.since(at) {
		var s talkSaid
		_ = json.Unmarshal([]byte(l), &s)
		texts, places = append(texts, s.Text), append(places, s.Place)
	}
	return texts, places
}

// Only the person's lines and the tells to the person go out, from both homes, by time; the same
// words in both homes once; from any line's place a reader goes on with what came after it, also in
// a follow started anew and after a mirror was written anew.
func TestTalkConversation(t *testing.T) {
	dir := talkHarbor(t)
	own, mirror := filepath.Join(dir, "voice.log"), mirrorOf(dir, "harbor·desk")
	t0 := time.Now().Add(-time.Hour)
	line := func(s int, m msg.Message) string {
		return msg.FormatVoice(t0.Add(time.Duration(s)*time.Second), m) + "\n"
	}
	me := func(s int, text string) string {
		return line(s, msg.Message{Kind: msg.Tell, From: "captain", To: "harbor", Text: text})
	}
	tell := func(s int, text string) string {
		return line(s, msg.Message{Kind: msg.Tell, From: "harbor", To: "captain", About: "re: 1", Text: text})
	}
	var noise string
	for _, m := range []msg.Message{
		{Kind: msg.Tell, From: "harbor", To: "harbor-desk", Text: "NO for captain: between homes"},
		{Kind: msg.Tell, From: "scout", To: "harbor", Text: "NO a deckhand"},
		{Kind: msg.Ask, From: "harbor", To: "captain", Text: "NO not a tell"},
		{Kind: msg.Words, From: "harbor", About: "turn", Text: "NO thought"},
		{Kind: msg.Words, From: "captain", About: "turn", Text: "NO thought"},
		{Kind: msg.Made, From: "harbor", About: "state", Text: "NO state"},
		{Kind: msg.Need, From: "captain's keeper", Text: "NO news"},
	} {
		noise += line(5, m)
	}
	put := func(path, text string) { // whole, as a mirror comes
		_ = os.WriteFile(path+".tmp", []byte(text), 0o644)
		if err := os.Rename(path+".tmp", path); err != nil {
			t.Fatal(err)
		}
	}
	ownText := me(0, "console") + noise + me(20, "ok") + me(21, "ok") + "not a voice line NO\n" + tell(40, "from here")
	mirrorText := me(2, "console") + noise + tell(10, "from desk") + me(22, "ok") + me(23, "ok") + me(90, "ok")
	put(own, ownText)
	put(mirror, mirrorText)
	want := []string{"console", "from desk", "ok", "ok", "from here", "ok"}
	p, at := talkOf(t, dir), talkPlace{ends: map[string]int64{}}
	texts, ids := talkTexts(p, &at)
	if fmt.Sprint(texts) != fmt.Sprint(want) {
		t.Fatalf("out went %q, want %q", texts, want)
	}
	check := func(want []string) {
		t.Helper()
		for i, id := range ids { // a follow started anew, and the one that runs
			for _, p := range []*talk{p, talkOf(t, dir)} {
				at, ok := placeOf(id)
				if texts, _ := talkTexts(p, &at); !ok || fmt.Sprint(texts) != fmt.Sprint(want[i+1:]) {
					t.Errorf("after %d (%s): %q, want %q", i, id, texts, want[i+1:])
				}
			}
		}
	}
	check(want)
	// the mirror anew with a late line of an earlier time, and the twin of a line here
	ownText += me(100, "again")
	put(own, ownText)
	more, _ := talkTexts(p, &at)
	put(mirror, mirrorText+tell(95, "late from desk")+me(103, "again"))
	late, _ := talkTexts(p, &at)
	if none, _ := talkTexts(p, &at); fmt.Sprint(more, late, none) != "[again] [late from desk] []" {
		t.Errorf("then %q %q %q", more, late, none)
	}
	check(append(want, "late from desk", "again"))
	// a voice replaced by a smaller one: what is later than what the reader saw
	put(own, tell(50, "old")+tell(200, "anew"))
	if texts, _ := talkTexts(p, &at); fmt.Sprint(texts) != "[anew]" {
		t.Errorf("after a replaced voice: %q", texts)
	}
}

// The command: JSON lines with a place to go on from and the channel, {} once all is out, then what
// comes; without --talk the same voice is followed as ever.
func TestFollowTalk(t *testing.T) {
	dir := talkHarbor(t)
	ta := newApp(t, "by phone")
	if code := ta.main(t.Context(), []string{"append", dir, "words", "by console"}); code != 0 {
		t.Fatal(ta.err.String())
	}
	if code := ta.main(t.Context(), []string{"append", "--via", "phone", "--file", "-", dir, "words"}); code != 0 {
		t.Fatal(ta.err.String())
	}
	_ = msg.AppendVoice(filepath.Join(dir, "voice.log"), time.Now(), msg.Message{Kind: msg.Made, From: "harbor", Text: "NO round"})
	followed := func(until string, args ...string) []string {
		t.Helper()
		ctx, stop := context.WithCancel(t.Context())
		var out lockedBuf
		fa := newApp(t, "")
		fa.app.out = &out
		ended := make(chan int)
		go func() { ended <- fa.main(ctx, append([]string{"follow", dir}, args...)) }()
		waitFor(t, &out, until)
		stop()
		if code := <-ended; code != 0 {
			t.Errorf("follow %q: %d %s", args, code, fa.err.String())
		}
		return strings.Split(strings.TrimSpace(out.String()), "\n")
	}
	ls := followed("{}", "--talk")
	if len(ls) != 3 || ls[2] != "{}" {
		t.Fatalf("follow --talk: %q", ls)
	}
	var first, second map[string]any
	_ = json.Unmarshal([]byte(ls[0]), &first)
	_ = json.Unmarshal([]byte(ls[1]), &second)
	if first["text"] != "by console" || first["via"] != "" || second["text"] != "by phone" || second["via"] != "phone" || second["me"] != true || len(second) != 5 {
		t.Errorf("said: %v %v", first, second)
	}
	_ = toPerson(dir, mustRead(t, dir), "An answer.")
	if ls := followed("{}", "--talk", "--after", fmt.Sprint(second["place"])); len(ls) != 2 || !strings.Contains(ls[0], `"An answer."`) || !strings.Contains(ls[0], `"me":false`) {
		t.Errorf("after the second: %q", ls)
	}
	if ls := followed("{}", "--talk", "--last", "2"); len(ls) != 3 || !strings.Contains(ls[0], "by phone") {
		t.Errorf("the last 2: %q", ls)
	}
	if ls := followed("An answer."); len(ls) != 4 || !strings.Contains(ls[1], "[tell from captain → harbor · via phone] by phone") || !strings.Contains(ls[2], "NO round") {
		t.Errorf("follow: %q", ls)
	}
}

// The same key is taken once and answered the same: again, and by eight calls at the same time.
// Another channel's key of that name is another.
func TestAppendKeyOnce(t *testing.T) {
	dir := talkHarbor(t)
	call := func(via, key, text string) string {
		ta := newApp(t, "")
		if code := ta.main(context.Background(), []string{"append", "--via", via, "--key", key, dir, "words", text}); code != 0 {
			t.Errorf("append: %d %s", code, ta.err.String())
		}
		return ta.out.String()
	}
	_ = call("phone", "k0", "before")
	want := call("phone", "k1", "ahoy")
	if got := call("phone", "k1", "ahoy"); got != want || want == "0\n" {
		t.Errorf("the same key gave %q, then %q", want, got)
	}
	ids, wg := make([]string, 8), sync.WaitGroup{}
	for i := range ids {
		wg.Go(func() { ids[i] = call("phone", "k2", "at once") })
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] || id == want {
			t.Errorf("at once: %q", ids)
			break
		}
	}
	_ = call("other", "k1", "another channel")
	if in := boxTexts(dir, "inbox"); len(in) != 4 {
		t.Errorf("inbox: %q", in)
	}
	vs, _, _ := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0)
	if len(vs) != 4 || vs[1].About != "via phone" || vs[3].About != "via other" {
		t.Errorf("voice: %+v", vs)
	}
	for _, bad := range [][]string{{"--via", "Phone"}, {"--via", "a b"}, {"--via", strings.Repeat("a", 25)}, {"--key", "a b"}, {"--via", "phone", "--from", "desk"}} {
		if code := newApp(t, "").main(context.Background(), append([]string{"append", dir, "words", "x"}, bad...)); code != 2 {
			t.Errorf("%q: %d", bad, code)
		}
	}
}
