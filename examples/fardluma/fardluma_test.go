package fardluma

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/havluma/oar"
)

// model answers with the next of its replies and keeps the prompts.
type model struct {
	mu      sync.Mutex
	replies []string
	prompts []string // the last message of each call
	seen    []string // all the messages of each call
	pages   []int    // the pages (assistant messages) each call carried
	systems []string
}

func (m *model) Stream(_ context.Context, req oar.Request, _ func(oar.Delta)) (oar.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var all []string
	pages := 0
	for _, msg := range req.Messages {
		all = append(all, msg.Content[0].Text)
		if msg.Role == "assistant" {
			pages++
		}
	}
	m.prompts = append(m.prompts, req.Messages[len(req.Messages)-1].Content[0].Text)
	m.seen = append(m.seen, strings.Join(all, "\n"))
	m.pages = append(m.pages, pages)
	m.systems = append(m.systems, req.System)
	text := `{"text": "the water is wide", "ask": false}`
	if len(m.replies) > 0 {
		text, m.replies = m.replies[0], m.replies[1:]
	}
	return oar.Response{StopReason: "end_turn", Message: oar.Message{Role: "assistant", Content: []oar.Block{{Type: "text", Text: text}}}}, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newSea(m *model, caps Caps) (*Sea, *clock) {
	c := &clock{time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC)}
	return &Sea{Trunk: Trunk("You are the sea."), Caps: caps, Cfg: oar.Config{Client: m, Model: "claude-haiku-test"}, Now: c.now}, c
}

var open = Caps{MinGap: 5 * time.Second, Journeys: 50, Daily: 100, Idle: 30 * time.Minute, Pages: 12}

// visit is one browser: its cookie.
type visit struct {
	sea    http.Handler
	cookie *http.Cookie
}

func (v *visit) do(method, say string) *httptest.ResponseRecorder {
	var r *http.Request
	if method == "POST" {
		r = httptest.NewRequest("POST", "/", strings.NewReader(url.Values{"say": {say}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest("GET", "/", nil)
	}
	r.Header.Set("Accept-Language", "sv-SE,sv;q=0.9,en;q=0.8")
	if v.cookie != nil {
		r.AddCookie(v.cookie)
	}
	w := httptest.NewRecorder()
	v.sea.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == cookie {
			v.cookie = c
		}
	}
	return w
}

func TestFrame(t *testing.T) {
	s, _ := newSea(&model{}, open)
	s.Footer = FooterOf(".") // this vessel's own [open.journey]
	w := (&visit{sea: s}).do("GET", "")
	body := w.Body.String()
	for _, want := range []string{"What is your vessel name?", `name="say"`, "border-bottom: 1px solid", "place-items: center",
		`href="https://github.com/havluma"`, "🌊 🐋 💃 🦦", `lang="sv-SE"`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in\n%s", want, body)
		}
	}
	if w.Code != 200 {
		t.Errorf("code %d", w.Code)
	}
	r := httptest.NewRecorder()
	s.ServeHTTP(r, httptest.NewRequest("GET", "/x", nil))
	if r.Code != 404 {
		t.Errorf("/x: %d", r.Code)
	}
}

// The page's CSP lets it load its own favicon (img-src falls back to default-src 'none').
func TestCSPAllowsFavicon(t *testing.T) {
	s, _ := newSea(&model{}, open)
	csp := (&visit{sea: s}).do("GET", "").Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "img-src 'self';") || !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("csp %q", csp)
	}
}

func TestFavicon(t *testing.T) {
	s, _ := newSea(&model{}, open)
	for _, path := range []string{"/favicon.svg", "/favicon.ico"} {
		r := httptest.NewRecorder()
		s.ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		if r.Code != 200 || r.Header().Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(r.Body.String(), "<svg") {
			t.Errorf("%s: %d %q %q", path, r.Code, r.Header().Get("Content-Type"), r.Body.String())
		}
	}
	body := (&visit{sea: s}).do("GET", "").Body.String()
	for _, want := range []string{`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`, `<meta name="theme-color" content="#0c1b2a">`} {
		if !strings.Contains(body, want) {
			t.Errorf("no %q in head", want)
		}
	}
}

// The journey: a name begins it, the page is the model's text, escaped; a page that asks
// gets an input, one that does not a continue; the answer reaches the model.
func TestJourney(t *testing.T) {
	m := &model{replies: []string{
		"```json\n{\"text\": \"<script>alert(1)</script> Where to, Ägir?\", \"ask\": true}\n```",
		`{"text": "North, then.", "ask": false}`,
	}}
	s, c := newSea(m, open)
	v := &visit{sea: s}
	if w := v.do("POST", "Ägir"); w.Code != http.StatusSeeOther || v.cookie == nil {
		t.Fatalf("%d %v", w.Code, v.cookie)
	}
	body := v.do("GET", "").Body.String()
	if strings.Contains(body, "<script>") || !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt; Where to, Ägir?") || !strings.Contains(body, `name="say"`) {
		t.Fatalf("not escaped or no input:\n%s", body)
	}
	if !strings.Contains(m.prompts[0], `"Ägir"`) || !strings.Contains(m.prompts[0], `"sv-SE"`) || !strings.Contains(m.systems[0], "You are the sea.") {
		t.Errorf("first prompt %q", m.prompts[0])
	}
	c.t = c.t.Add(10 * time.Second)
	v.do("POST", "north")
	body = v.do("GET", "").Body.String()
	if !strings.Contains(m.prompts[1], `The sailor answers now: "north"`) || !strings.Contains(m.seen[1], "Where to, Ägir?") {
		t.Errorf("second prompt %q", m.prompts[1])
	}
	if !strings.Contains(body, "North, then.") || strings.Contains(body, `name="say"`) || !strings.Contains(body, ">continue<") {
		t.Errorf("a page that asks nothing:\n%s", body)
	}
}

// Each visitor is a branch of its own; the context rolls; idle branches are dropped.
func TestBranches(t *testing.T) {
	m := &model{}
	s, c := newSea(m, open)
	a, b := &visit{sea: s}, &visit{sea: s}
	a.do("POST", "Alba")
	a.do("GET", "")
	b.do("POST", "Bris")
	b.do("GET", "")
	if s.Journeys() != 2 || a.cookie.Value == b.cookie.Value {
		t.Fatalf("%d journeys", s.Journeys())
	}
	if strings.Contains(m.seen[1], "Alba") {
		t.Errorf("b's branch sees a's: %q", m.seen[1])
	}
	for i := 0; i < Keep+3; i++ {
		c.t = c.t.Add(10 * time.Second)
		a.do("POST", "")
		a.do("GET", "")
	}
	if n := m.pages[len(m.pages)-1]; n != Keep {
		t.Errorf("the context holds %d pages, not %d", n, Keep)
	}
	c.t = c.t.Add(31 * time.Minute)
	if s.Journeys(); !strings.Contains(a.do("GET", "").Body.String(), "What is your vessel name?") || s.Journeys() != 0 {
		t.Errorf("idle branches stay: %d", s.Journeys())
	}
}

// Over a cap: a calm page, and no model call.
func TestCaps(t *testing.T) {
	m := &model{}
	s, c := newSea(m, Caps{MinGap: 5 * time.Second, Journeys: 1, Daily: 3, Idle: time.Hour, Pages: 12})
	a := &visit{sea: s}
	a.do("POST", "Alba")
	if w := a.do("POST", ""); w.Code != http.StatusSeeOther { // a page pending: shown, not refused
		t.Errorf("while pending: %d %s", w.Code, w.Body.String())
	}
	if w := (&visit{sea: s}).do("POST", "Bris"); w.Code != 429 || !strings.Contains(w.Body.String(), "come back tomorrow") && !strings.Contains(w.Body.String(), "Come back tomorrow") {
		t.Errorf("too many journeys: %d %s", w.Code, w.Body.String())
	}
	a.do("GET", "")
	for i := 0; i < 2; i++ {
		c.t = c.t.Add(10 * time.Second)
		a.do("POST", "")
		a.do("GET", "")
	}
	c.t = c.t.Add(10 * time.Second)
	if w := a.do("POST", ""); w.Code != 429 || !strings.Contains(w.Body.String(), "Come back tomorrow.") {
		t.Errorf("past the daily budget: %d", w.Code)
	}
	if len(m.prompts) != 3 {
		t.Errorf("%d model calls, want 3", len(m.prompts))
	}
	c.t = c.t.Add(24 * time.Hour)
	if w := a.do("POST", ""); w.Code != http.StatusSeeOther {
		t.Errorf("a new day: %d", w.Code)
	}
}

func TestReplyLangModel(t *testing.T) {
	if p := Reply("just words"); p.Text != "just words" || p.Ask {
		t.Errorf("%+v", p)
	}
	for h, want := range map[string]string{"": "en", "*": "en", "da, en-GB;q=0.8": "da", "en;q=0.5, sv;q=0.9": "sv", "<x>": "en"} {
		if got := Lang(h); got != want {
			t.Errorf("Lang(%q) = %q, want %q", h, got, want)
		}
	}
	if got := Model("anthropic:haiku", ""); got != oar.Families["haiku"].ID || !strings.HasPrefix(got, "claude-haiku-") {
		t.Errorf("haiku: %q", got)
	}
	if got := Model("anthropic:haiku", "claude-x"); got != "claude-x" {
		t.Errorf("override: %q", got)
	}
}

// A double click while a page is pending: a redirect to it, and one page written.
func TestDoublePost(t *testing.T) {
	m := &model{}
	s, _ := newSea(m, open)
	v := &visit{sea: s}
	for i := 0; i < 2; i++ {
		if w := v.do("POST", "Alba"); w.Code != http.StatusSeeOther {
			t.Fatalf("post %d: %d %s", i, w.Code, w.Body.String())
		}
	}
	v.do("GET", "")
	if len(m.prompts) != 1 {
		t.Errorf("%d pages written, want 1", len(m.prompts))
	}
}

// A submit 1 s after the page finished waits out the rest of the gap, then is served.
func TestGapWaits(t *testing.T) {
	m := &model{}
	s, c := newSea(m, Caps{MinGap: 2 * time.Second, Journeys: 50, Daily: 100, Idle: time.Hour, Pages: 12})
	v := &visit{sea: s}
	v.do("POST", "Alba")
	v.do("GET", "")
	c.t = c.t.Add(time.Second)
	start := time.Now()
	if w := v.do("POST", ""); w.Code != http.StatusSeeOther {
		t.Fatalf("too soon: %d %s", w.Code, w.Body.String())
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 1500*time.Millisecond {
		t.Errorf("waited %v, want about 1s", d)
	}
	v.do("GET", "")
	if len(m.prompts) != 2 {
		t.Errorf("%d pages written, want 2", len(m.prompts))
	}
}

func TestNoFooter(t *testing.T) {
	s, _ := newSea(&model{}, open)
	if body := (&visit{sea: s}).do("GET", "").Body.String(); strings.Contains(body, "<footer>") {
		t.Errorf("a footer without one declared:\n%s", body)
	}
	if f := FooterOf(t.TempDir()); f != (Footer{}) {
		t.Errorf("a footer without vessel.toml: %+v", f)
	}
}
