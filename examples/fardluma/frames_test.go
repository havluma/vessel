package fardluma

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Frames are capped (count, lines, columns), padded to one size; too few or empty: none.
func TestFramesCapsAndPads(t *testing.T) {
	long := strings.Repeat("~", 60)
	tall := strings.Repeat("x\n", 12)
	got := Frames([]string{"a\n" + long, "b", tall, "c", "d", "e"})
	if len(got) != maxFrames {
		t.Fatalf("frames %d", len(got))
	}
	for i, f := range got {
		if len(f) != maxLines {
			t.Errorf("frame %d: %d lines", i, len(f))
		}
		for _, l := range f {
			if utf8.RuneCountInString(l) != maxCols {
				t.Errorf("frame %d: line %q not %d wide", i, l, maxCols)
			}
		}
	}
	for _, bad := range [][]string{nil, {}, {"only one"}, {"", "  \n ", "x"}} {
		if f := Frames(bad); f != nil {
			t.Errorf("%q: %q, want none", bad, f)
		}
	}
	if f := Frames(calmSea); len(f) != 3 || len(f[0]) != 4 {
		t.Errorf("calm sea: %q", f)
	}
}

// The model's frames reach the page escaped, stacked in one hidden pre; no frames, no pre.
func TestFramesOnPage(t *testing.T) {
	m := &model{replies: []string{
		`{"text": "a light", "ask": false, "frames": ["<script>x</script>\n (*)", " (.)\n &"]}`,
		`{"text": "no light", "ask": false, "frames": []}`,
	}}
	s, _ := newSea(m, open)
	v := &visit{sea: s}
	if b := v.do("GET", "").Body.String(); !strings.Contains(b, `<pre class="scene" aria-hidden="true" style="--n:3;--h:4">`) {
		t.Errorf("first page has no calm sea:\n%s", b)
	}
	v.do("POST", "Ran")
	b := v.do("GET", "").Body.String()
	if !strings.Contains(b, `style="--n:2;--h:2"`) || !strings.Contains(b, "&lt;script&gt;x&lt;/script&gt;\n (*)") ||
		!strings.Contains(b, "\n &amp;") || strings.Contains(b, "<script>") {
		t.Errorf("frames not on the page escaped:\n%s", b)
	}
	if !strings.Contains(s.Trunk, `"frames"`) {
		t.Error("the trunk does not ask for frames")
	}
	s.Now = func() time.Time { return time.Date(2026, 11, 21, 10, 0, 10, 0, time.UTC) }
	v.do("POST", "")
	b = v.do("GET", "").Body.String()
	if _, b, _ = strings.Cut(b, `<div class="new">`); !strings.Contains(b, "no light") || strings.Contains(b, "<pre") {
		t.Errorf("no frames should mean no pre:\n%s", b)
	}
}
