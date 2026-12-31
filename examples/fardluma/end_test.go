package fardluma

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The model is told page k of N; the last page has its text, "The End" and the button; the
// button drops the branch and goes back to the name.
func TestJourneyEnds(t *testing.T) {
	m := &model{replies: []string{
		`{"text": "Out we go.", "ask": true}`,
		`{"text": "Further.", "ask": false}`,
		`{"text": "Home at last, the lamp lit.", "ask": true, "frames": ["a\nb", "c\nd"]}`,
	}}
	caps := open
	caps.Pages = 3
	s, c := newSea(m, caps)
	v := &visit{sea: s}
	var body string
	for i, say := range []string{"Alba", "north", ""} {
		c.t = c.t.Add(10 * time.Second)
		if w := v.do("POST", say); w.Code != http.StatusSeeOther {
			t.Fatalf("page %d: %d", i+1, w.Code)
		}
		body = v.do("GET", "").Body.String()
	}
	for i, want := range []string{"This is page 1 of 3.", "This is page 2 of 3.", "This is page 3 of 3."} {
		if !strings.Contains(m.prompts[i], want) {
			t.Errorf("prompt %d: %q", i+1, m.prompts[i])
		}
	}
	if !strings.Contains(m.prompts[2], "last page") || strings.Contains(m.prompts[1], "last page") {
		t.Errorf("the last page is not told: %q", m.prompts[2])
	}
	if !strings.Contains(body, "Home at last, the lamp lit.") || !strings.Contains(body, `class="scene"`) ||
		!strings.Contains(body, `<p class="end">Slut</p>`) || !strings.Contains(body, `name="again"`) ||
		!strings.Contains(body, ">Start a new journey<") || strings.Contains(body, `name="say"`) || strings.Contains(body, ">continue<") {
		t.Fatalf("the last page:\n%s", body)
	}

	// Past the end nothing more is written.
	c.t = c.t.Add(10 * time.Second)
	v.do("POST", "")
	if len(m.prompts) != 3 || !strings.Contains(v.do("GET", "").Body.String(), "Slut") {
		t.Errorf("written past the end: %d calls", len(m.prompts))
	}

	// The button: the branch is gone, the name page is back.
	r := httptest.NewRequest("POST", "/", strings.NewReader("again=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(v.cookie)
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther || s.Journeys() != 0 {
		t.Fatalf("again: %d, %d journeys", w.Code, s.Journeys())
	}
	if body := v.do("GET", "").Body.String(); !strings.Contains(body, "What is your vessel name?") {
		t.Errorf("not back at the name:\n%s", body)
	}
}

func TestTheEnd(t *testing.T) {
	for lang, want := range map[string]string{"sv-SE": "Slut", "de": "Ende", "en-GB": "The End", "xx": "The End"} {
		if got := TheEnd(lang); got != want {
			t.Errorf("%s: %q", lang, got)
		}
	}
	if CapsOf(func(string) string { return "" }).Pages != 12 || CapsOf(func(k string) string {
		if k == "FARDLUMA_PAGES" {
			return "5"
		}
		return ""
	}).Pages != 5 {
		t.Error("FARDLUMA_PAGES")
	}
}
