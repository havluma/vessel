package runner

import (
	"testing"

	"github.com/havluma/carrier/msg"
)

// A turn's About says why it ran: its inbox's senders, wake or job; the captain's words alone say nothing more.
func TestCause(t *testing.T) {
	tell := msg.Message{Kind: msg.Tell, From: "webapp", Text: "the build is green"}.String()
	ask := msg.Message{Kind: msg.Ask, From: "vant", Text: "which port?"}.String()
	done := msg.Message{Kind: msg.Done, From: "thread1v", Text: "pushed"}.String()
	for _, c := range []struct{ text, cause, about string }{
		{tell, "by: webapp tell", "turn · by: webapp tell"},
		{tell + "\n\n" + tell + "\n\n" + ask, "by: webapp tell, vant ask", "turn · by: webapp tell, vant ask"},
		{done, "by: thread1v done", "turn · by: thread1v done"},
		{"[wake 3] The wait is over: in 2m. look again", "by: wake 3", "turn · by: wake 3"},
		{"[job j7 ended] go test ./...\nok", "by: job j7", "turn · by: job j7"},
		{"(id 120)\ncaptain: how goes it?", "", "turn"},
		{"(id 120)\ncaptain: and this?\n\n[wake 1] The wait is over: at 17:00.", "by: wake 1", "turn · by: wake 1"},
	} {
		if got := cause(c.text); got != c.cause {
			t.Errorf("cause(%q) = %q, want %q", c.text, got, c.cause)
		}
		a := &app{cause: cause(c.text)}
		if got := a.turnAbout(""); got != c.about {
			t.Errorf("about of %q = %q, want %q", c.text, got, c.about)
		}
	}
	if got := (&app{cause: "by: webapp tell"}).turnAbout("re: 120"); got != "turn · re: 120 · by: webapp tell" {
		t.Errorf("with re: %q", got)
	}
}
