package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// A harbor: two messages are one turn; its final text after the captain's words is its words, never a
// tell to the captain nor a made (only the answer act reaches him); the
// keep act marks; a rest compacts its conversation with its anchors and marks word for word.
func TestHarborTurnAndRest(t *testing.T) {
	sea := t.TempDir()
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	toml := "[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n[content]\nanchors = \"ANCHORS.md\"\nmarks = \"harbor.keep.json\"\n" +
		"[allowed]\nacts = [\"say\", \"answer\", \"wake\", \"chore\", \"rest\"]\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "ANCHORS.md"), []byte("Never print secrets, promised 24 Nov."), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = sea
	ta.client = &fakeModel{steps: []oar.Response{calls("k1", "keep", map[string]string{"text": "the captain likes short lines"}), says("Hello captain.")}}
	inbox := filepath.Join(dir, "run", "inbox")
	_ = addInbox(inbox, "news: a deckhand is back")
	_ = addInbox(inbox, "captain: hello")
	ta.ownTurn(context.Background(), dir)
	m, _ := vessel.Read(dir)
	vs, _, _ := msg.ReadVoice(m.VoiceFile(dir), 0)
	for _, v := range vs {
		if v.To == "captain" || v.Kind == msg.Made {
			t.Fatalf("its final text reached the captain by itself: %+v", vs)
		}
	}
	req := ta.client.(*fakeModel).reqs
	if b, _ := json.Marshal(req[0].Messages); !strings.Contains(string(b), "a deckhand is back") || !strings.Contains(string(b), "captain: hello") {
		t.Errorf("not one turn: %s", b)
	}
	_ = addInbox(inbox, "news: [maren: rest now]")
	ta.ownTurn(context.Background(), dir)
	b, _ := os.ReadFile(filepath.Join(dir, "run", "conversation.jsonl"))
	if !strings.Contains(string(b), "Never print secrets, promised 24 Nov.") || !strings.Contains(string(b), "the captain likes short lines") {
		t.Errorf("the rest's brief lacks anchors or marks: %s", b)
	}
	if out, err := ta.harborActs(dir, m)[3].Run(context.Background(), json.RawMessage(`{"in":"2m","then":"look"}`)); err != nil || len(vessel.Waits(dir)) != 1 {
		t.Errorf("wake: %q %v", out, err)
	}
}

// TestPersonErikKeepsTexts: with [vessel] person = "Erik" every text that names the person is
// the one the harbor had before the name was configurable (copied from bf749916, word for word);
// the legacy role "erik" still reads as the person.
func TestPersonErikKeepsTexts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\nperson = \"Erik\"\npurpose = \"a companion\"\n[allowed]\nacts = [\"say\", \"answer\"]\n"), 0o644)
	m, err := vessel.Read(dir)
	if err != nil || m.PersonName() != "Erik" {
		t.Fatalf("person %q %v", m.PersonName(), err)
	}
	name := m.PersonName()
	base := "Lines in your messages that begin with \"Erik: \" are Erik's words. Only the answer tool reaches Erik: your final text is your inner talk, " +
		"never sent to him. Keep (keep) what must survive a rest word for word. " +
		"A bash call longer than 15 s goes away as a job; its result arrives later as news. Answer what is in front of you now; never sleep, poll or loop to wait for a job.\n\n"
	if got := harborIntro(name); got != base {
		t.Errorf("harborIntro:\n got %q\nwant %q", got, base)
	}
	id, err := appendWords(dir, "words", "how is the tide?", "")
	if err != nil {
		t.Fatal(err)
	}
	inbox := takeInbox(filepath.Join(dir, "run", "inbox"))
	if want := fmt.Sprintf("(id %d)\nErik: %s", id, "how is the tide?"); inbox != want {
		t.Errorf("inbox line %q, want %q", inbox, want)
	}
	if ids := personIDs(name, inbox); len(ids) != 1 || ids[0] != fmt.Sprint(id) {
		t.Errorf("ids %v, want [%d]", ids, id)
	}
	var desc string
	for _, tl := range newApp(t, "").harborActs(dir, m) {
		if tl.Def.Name == "answer" {
			desc = tl.Def.Description
		}
	}
	if want := "Answer Erik from a turn of your own (news): it shows in his console as your answer."; desc != want {
		t.Errorf("answer tool description %q, want %q", desc, want)
	}
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.Local)
	for _, c := range [][2]string{
		{answeredLine(name, "7", "harbor·laptop", at), fmt.Sprintf("Erik %s: answered by %s at %s", "7", "harbor·laptop", at.Format("15:04:05"))},
		{unansweredThen(name, "7", "harbor·laptop"), fmt.Sprintf("Erik %s unanswered by %s after %s: answer him now (answer tool)", "7", "harbor·laptop", "5 min")},
		{forPerson(name) + "hi", "for Erik: " + "hi"},
		{laneHead(name) + personRef(name) + " said: ", "[erik lane] " + "Erik said: "},
		{waitEv(name, false) + " " + waitEv(name, true), "erikwait" + " " + "erikwait.lane"},
		{personSlug(name) + ".jsonl " + personSlug(name) + "-turn " + personSlug(name), "erik.jsonl erik-turn erik"},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	if now, want := newApp(t, "").laneNow(dir, m), "now (live state at this lane turn; do not ask Erik or a keeper to start what runs here):\nrunning deckhands: "; !strings.HasPrefix(now, want) {
		t.Errorf("laneNow %q, want it to begin %q", now, want)
	}
	if out, err := newApp(t, "").answer(dir, m, "Quiet."); err != nil || out != "said to Erik" {
		t.Errorf("answer: %q %v, want %q", out, err, "said to Erik")
	}
	if !isPerson("erik") || !isPerson("captain") {
		t.Error("the legacy role and the new one both name the person")
	}
}
