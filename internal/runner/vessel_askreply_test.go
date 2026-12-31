package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
)

// An ask in the inbox answered in plain final text (no say) puts that text in the asker's inbox.
func TestAskAnsweredInPlainTextReachesAsker(t *testing.T) {
	sea := t.TempDir()
	dir, harbor := filepath.Join(sea, "backend"), filepath.Join(sea, "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"backend\"\nkind = \"keeper\"\npurpose = \"keeps a repo\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[HarborEnv] = harbor
	ta.client = &fakeModel{steps: []oar.Response{says("all green")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "[ask from harbor]\nis it green?")
	ta.ownTurn(context.Background(), dir)
	if got := takeInbox(filepath.Join(harbor, "run", "inbox")); got != "[tell from backend]\nall green" {
		t.Errorf("asker's inbox: %q", got)
	}
}

// A turn on a message of a thread ("re: 120" in its head, or a child's end line) says the thread:
// its made line's About and its say carry "re: 120".
func TestTurnCarriesThread(t *testing.T) {
	for _, c := range []struct{ in, about, reply string }{
		{"[ask from harbor · re: 120]\nis it green?", "turn · re: 120 · by: harbor ask", "[tell from backend · re: 120]\nall green"},
		{"Your child dh ended (re: 120). Its last words:\nIts report: DONE", "turn · re: 120", ""},
	} {
		sea := t.TempDir()
		dir, harbor := filepath.Join(sea, "backend"), filepath.Join(sea, "harbor")
		_ = os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"backend\"\nkind = \"keeper\"\npurpose = \"keeps a repo\"\n"), 0o644)
		ta := newApp(t, "")
		ta.login(t)
		ta.vars[HarborEnv] = harbor
		ta.client = &fakeModel{steps: []oar.Response{says("all green")}}
		_ = addInbox(filepath.Join(dir, "run", "inbox"), c.in)
		ta.ownTurn(context.Background(), dir)
		if got := takeInbox(filepath.Join(harbor, "run", "inbox")); got != c.reply {
			t.Errorf("%q: harbor's inbox %q, want %q", c.in, got, c.reply)
		}
		voice, _, _ := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0)
		about := ""
		for _, v := range voice {
			if v.Kind == msg.Made {
				about = v.About
			}
		}
		if about != c.about {
			t.Errorf("%q: made line about %q, want %q", c.in, about, c.about)
		}
	}
}
