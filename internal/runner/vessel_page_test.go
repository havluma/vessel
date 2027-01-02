package runner

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

const pageTable = "[window]\naddr = \"127.0.0.1:0\"\nlogin = \"ada@example\"\n"

// pageHarbor is a harbor folder with more in its manifest.
func pageHarbor(t *testing.T, more string) string {
	t.Helper()
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "run", "mirror"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\nperson = \"Ada\"\n"+more), 0o644)
	return dir
}

func pageOf(t *testing.T, dir string) *page {
	return newPage(t.Context(), dir, mustRead(t, dir))
}

// pageAsk is a request as tailscale serve passes it on, with the headers in more over its own ("": none).
func pageAsk(p http.Handler, method, path, body string, more map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	h := map[string]string{"Host": "home.example.ts.net", "Tailscale-User-Login": "ada@example"}
	if method == "POST" {
		h["Origin"], h["Content-Type"] = "https://home.example.ts.net", "application/json"
	}
	for k, v := range more {
		h[k] = v
	}
	for k, v := range h {
		if k == "Host" {
			r.Host = v
		} else if v != "" {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func TestPageGuard(t *testing.T) {
	dir := pageHarbor(t, pageTable)
	p := pageOf(t, dir)
	say := `{"id":"00000000-aaaa","text":"hi"}`
	for _, c := range []struct {
		name, method, path, body string
		more                     map[string]string
		code                     int
	}{
		{"page", "GET", "/", "", nil, 200},
		{"loopback with port", "GET", "/page.js", "", map[string]string{"Host": "127.0.0.1:8377"}, 200},
		{"no login", "GET", "/", "", map[string]string{"Tailscale-User-Login": ""}, 403},
		{"wrong login", "GET", "/events", "", map[string]string{"Tailscale-User-Login": "eve@example"}, 403},
		{"wrong login, no such path", "GET", "/x", "", map[string]string{"Tailscale-User-Login": "eve@example"}, 403},
		{"foreign host", "GET", "/", "", map[string]string{"Host": "evil.example"}, 403},
		{"foreign host that looks like it", "GET", "/", "", map[string]string{"Host": "ts.net.evil.example"}, 403},
		{"foreign origin", "POST", "/say", say, map[string]string{"Origin": "https://evil.example"}, 403},
		{"no origin", "POST", "/say", say, map[string]string{"Origin": ""}, 403},
		{"null origin", "POST", "/say", say, map[string]string{"Origin": "null"}, 403},
		{"form", "POST", "/say", say, map[string]string{"Content-Type": "text/plain"}, 415},
		{"too big", "POST", "/say", `{"id":"00000000-aaaa","text":"` + strings.Repeat("a", 16<<10) + `"}`, nil, 413},
		{"no id", "POST", "/say", `{"text":"hi"}`, nil, 400},
		{"no text", "POST", "/say", `{"id":"00000000-aaaa","text":" "}`, nil, 400},
	} {
		w := pageAsk(p, c.method, c.path, c.body, c.more)
		if w.Code != c.code || c.code != 200 && w.Body.Len() > 0 {
			t.Errorf("%s: %d %q, want %d", c.name, w.Code, w.Body, c.code)
		}
	}
	if exists(filepath.Join(dir, "voice.log")) {
		t.Error("a refused POST reached the voice")
	}
}

// A page without a loopback address or a login stays shut and says why in one line; without the
// table there is no page and no line.
func TestPageStaysShut(t *testing.T) {
	for table, want := range map[string]string{
		"": "",
		"[window]\naddr = \"0.0.0.0:8377\"\nlogin = \"ada@example\"\n":   "not a loopback address",
		"[window]\naddr = \"192.0.2.1:8377\"\nlogin = \"ada@example\"\n": "not a loopback address",
		"[window]\naddr = \":8377\"\nlogin = \"ada@example\"\n":          "not a loopback address",
		"[window]\nlogin = \"ada@example\"\n":                            "not a loopback address",
		"[window]\naddr = \"127.0.0.1:0\"\n":                             "login is not set",
	} {
		ta := newApp(t, "")
		ta.ready = func(at string) { t.Errorf("%q opened at %s", table, at) }
		ta.openPage(t.Context(), pageHarbor(t, table))()
		if out := ta.out.String(); !strings.Contains(out, want) || strings.Count(out, "\n") != min(len(want), 1) {
			t.Errorf("%q: %q", table, out)
		}
	}
}

// The id of words taken once is not taken again, also by a harbor that started anew.
func TestPageSayOnce(t *testing.T) {
	dir := pageHarbor(t, pageTable)
	for range 2 {
		p := pageOf(t, dir)
		for range 2 {
			if w := pageAsk(p, "POST", "/say", `{"id":"00000000-aaaa","text":"ahoy\nthere"}`, nil); w.Code != 204 {
				t.Fatal(w.Code)
			}
		}
	}
	vs, _, _ := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0)
	if in := boxTexts(dir, "inbox"); len(in) != 1 || in[0] != "(id 0)\nAda: ahoy\nthere" {
		t.Errorf("inbox: %q", in)
	}
	if len(vs) != 1 || vs[0].About != "phone" || vs[0].From != personRole || vs[0].Text != "ahoy\nthere" {
		t.Errorf("voice: %+v", vs)
	}
}

// pageTexts are the texts since gives a reader at at, and every id it gave.
func pageTexts(p *page, at *pagePlace) (texts, ids []string) {
	for _, e := range p.since(at) {
		id, data, _ := strings.Cut(strings.TrimSpace(e), "\n")
		_, text, _ := strings.Cut(data, `"text":"`)
		text, _, _ = strings.Cut(text, `"`)
		texts, ids = append(texts, text), append(ids, strings.TrimPrefix(id, "id: "))
	}
	return texts, ids
}

// Only the person's lines and the tells to the person go out, from both homes, by time; the same
// words in both homes once; from any event's id a reader goes on with what came after it, also in
// a page started anew and after a mirror was written anew.
func TestPageConversation(t *testing.T) {
	dir := pageHarbor(t, pageTable)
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
	p, at := pageOf(t, dir), pagePlace{ends: map[string]int64{}}
	texts, ids := pageTexts(p, &at)
	if fmt.Sprint(texts) != fmt.Sprint(want) {
		t.Fatalf("out went %q, want %q", texts, want)
	}
	check := func(want []string) {
		t.Helper()
		for i, id := range ids { // a page started anew, and the one that runs
			for _, p := range []*page{p, pageOf(t, dir)} {
				at, ok := placeOf(id)
				if texts, _ := pageTexts(p, &at); !ok || fmt.Sprint(texts) != fmt.Sprint(want[i+1:]) {
					t.Errorf("after %d (%s): %q, want %q", i, id, texts, want[i+1:])
				}
			}
		}
	}
	check(want)
	// the mirror anew with a late line of an earlier time, and the twin of a line here
	ownText += me(100, "again")
	put(own, ownText)
	more, _ := pageTexts(p, &at)
	put(mirror, mirrorText+tell(95, "late from desk")+me(103, "again"))
	late, _ := pageTexts(p, &at)
	if none, _ := pageTexts(p, &at); fmt.Sprint(more, late, none) != "[again] [late from desk] []" {
		t.Errorf("then %q %q %q", more, late, none)
	}
	check(append(want, "late from desk", "again"))
	// a voice replaced by a smaller one: what is later than what the reader saw
	put(own, tell(50, "old")+tell(200, "anew"))
	if texts, _ := pageTexts(p, &at); fmt.Sprint(texts) != "[anew]" {
		t.Errorf("after a replaced voice: %q", texts)
	}
}

// lockedBuffer is an output several goroutines write.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// vessel live opens the page while it lives, streams the last lines and new ones, goes on from
// Last-Event-ID, and closes it when it ends.
func TestLivePage(t *testing.T) {
	dir := pageHarbor(t, pageTable)
	m := mustRead(t, dir)
	for i := range 60 {
		_ = toPerson(dir, m, fmt.Sprintf("tell %d.", i))
	}
	ta, out, opened := newApp(t, ""), &lockedBuffer{}, make(chan string, 1)
	ta.app.out, ta.ready = out, func(at string) { opened <- at }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan error, 1)
	go func() { ended <- ta.live(ctx, []string{dir}) }()
	var addr string
	select {
	case addr = <-opened:
	case err := <-ended:
		t.Fatal(err, out)
	}
	read := func(id string, n int, then func()) (events []string) {
		r, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/events", nil)
		r.Header.Set("Tailscale-User-Login", "ada@example")
		r.Header.Set("Last-Event-ID", id)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		for sc := bufio.NewScanner(resp.Body); len(events) < n && sc.Scan(); {
			if l := sc.Text(); strings.HasPrefix(l, "id: ") {
				events = append(events, strings.TrimPrefix(l, "id: "))
			} else if strings.HasPrefix(l, "data: {") {
				events[len(events)-1] += " " + l
				if then != nil && len(events) == n-1 {
					then()
					then = nil
				}
			}
			if len(events) == n && !strings.Contains(events[n-1], "data") {
				sc.Scan()
				events[n-1] += " " + sc.Text()
			}
		}
		return events
	}
	evs := read("", 51, func() { _ = toPerson(dir, m, "live one.") })
	if len(evs) != 51 || !strings.Contains(evs[0], `"tell 10."`) || !strings.Contains(evs[50], `"live one."`) {
		t.Fatalf("%d events: %q", len(evs), evs)
	}
	id, _, _ := strings.Cut(evs[48], " ")
	if evs = read(id, 2, nil); !strings.Contains(evs[0], `"tell 59."`) || !strings.Contains(evs[1], `"live one."`) {
		t.Errorf("after %s: %q", id, evs)
	}
	_ = os.WriteFile(filepath.Join(dir, "run", LiveStop), nil, 0o644)
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if c, err := net.Dial("tcp", addr); err == nil {
		c.Close()
		t.Error("the page is open after the end")
	}
	if strings.Contains(out.String(), "tell 5") {
		t.Errorf("content in the log: %s", out)
	}
}

// A port that is taken is one log line; the page opens once it is free.
func TestPagePortTaken(t *testing.T) {
	old := pageRetry
	pageRetry = 20 * time.Millisecond
	t.Cleanup(func() { pageRetry = old })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dir := pageHarbor(t, strings.Replace(pageTable, "127.0.0.1:0", ln.Addr().String(), 1))
	ta, out, opened := newApp(t, ""), &lockedBuffer{}, make(chan string, 1)
	ta.app.out, ta.ready = out, func(at string) { opened <- at }
	stop := ta.openPage(t.Context(), dir)
	time.Sleep(200 * time.Millisecond)
	if s := out.String(); strings.Count(s, "\n") != 1 || !strings.Contains(s, "page not open, tried again each minute: ") {
		t.Errorf("log: %q", s)
	}
	ln.Close()
	select {
	case <-opened:
	case <-time.After(5 * time.Second):
		t.Error("never opened")
	}
	stop()
}

func TestWindowTable(t *testing.T) {
	if m := mustRead(t, pageHarbor(t, pageTable)); m.Window != (vessel.Window{Addr: "127.0.0.1:0", Login: "ada@example"}) {
		t.Errorf("%+v", m.Window)
	}
}
