package runner

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/havluma/carrier/msg"
)

// A say to a name that is no vessel here but a remote vessel in maren's config goes to the
// remote (as maren say does: POST <url>/say, a bearer token) and its reply is the say's result;
// a name that is neither still errors.
func TestSayRemoteVessel(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost || r.URL.Path != "/say" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		got = string(b)
		_, _ = io.WriteString(w, "seen it")
	}))
	defer srv.Close()
	oldRemote, oldSay := marenRemote, marenSay
	t.Cleanup(func() { marenRemote, marenSay = oldRemote, oldSay })
	marenRemote = func(name string) bool { return name == "lookout" }
	marenSay = func(name, kind, text string) (string, error) { // stands in for maren say (cmd/remotevessel.go remoteSay)
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/say", strings.NewReader(msg.Message{Kind: msg.Kind(kind), From: "the harbor", Text: text}.String()))
		req.Header.Set("Authorization", "Bearer test")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b), nil
	}
	sea := t.TempDir()
	_ = os.MkdirAll(filepath.Join(sea, "a", "run"), 0o755)
	_ = os.WriteFile(filepath.Join(sea, "a", "PURPOSE.md"), []byte("p"), 0o644)
	ta := newApp(t, "")
	out, err := ta.say(filepath.Join(sea, "a"), "lookout", "ask", "anything new?")
	if err != nil || !strings.Contains(out, "seen it") || !strings.Contains(got, "anything new?") {
		t.Errorf("say to lookout: %q %v (remote got %q)", out, err, got)
	}
	if v, _, _ := msg.ReadVoice(filepath.Join(sea, "a", "voice.log"), 0); len(v) != 1 || v[0].To != "lookout" {
		t.Errorf("voice %+v, want one line to lookout", v)
	}
	if _, err := ta.say(filepath.Join(sea, "a"), "nobody", "ask", "hi"); err == nil || !strings.Contains(err.Error(), `no vessel "nobody"`) {
		t.Errorf("say to nobody: %v", err)
	}
	_ = os.MkdirAll(filepath.Join(sea, "lookout", "run"), 0o755) // a local lookout goes first
	_ = os.WriteFile(filepath.Join(sea, "lookout", "PURPOSE.md"), []byte("p"), 0o644)
	marenSay = func(string, string, string) (string, error) { t.Error("a local vessel went remote"); return "", nil }
	_ = os.WriteFile(filepath.Join(sea, "lookout", "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644)
	if _, err := ta.say(filepath.Join(sea, "a"), "lookout", "ask", "hi"); err != nil || oldest(filepath.Join(sea, "lookout", "run", "inbox")) == "" {
		t.Errorf("local lookout: %v", err)
	}
}
