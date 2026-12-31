package fardluma

import (
	"html/template"
	"strconv"
	"strings"
	"unicode/utf8"
)

// The animation above a page's text: 2-4 small ASCII frames the model draws to fit the page,
// shown stacked in one <pre> and cycled by CSS alone (no script). The vessel only caps, pads and
// escapes them; frames that are missing or bad mean no animation, just the text.
const (
	maxFrames = 4
	maxLines  = 8
	maxCols   = 40
)

// calmSea is the first page's frames (the vessel name, before any model call).
var calmSea = []string{
	"\n  ~    ~~      ~     ~~     ~\n     ~     ~~     ~      ~~\n  ~~    ~      ~~     ~     ~~",
	"\n   ~    ~~      ~     ~~     ~\n    ~     ~~     ~      ~~\n   ~~    ~      ~~     ~     ~~",
	"\n    ~    ~~      ~     ~~     ~\n   ~     ~~     ~      ~~\n    ~~    ~      ~~     ~     ~~",
}

// Frames caps the model's frames: at most maxFrames, each at most maxLines lines of maxCols runes
// (longer lines cut, tabs as spaces, control runes dropped), trailing blank lines dropped, then
// every frame padded to the same lines and width. Fewer than two frames with anything drawn: nil.
func Frames(raw []string) [][]string {
	var out [][]string
	h, w := 0, 0
	for _, f := range raw {
		if len(out) == maxFrames {
			break
		}
		f = strings.ReplaceAll(strings.ReplaceAll(f, "\r\n", "\n"), "\t", "    ")
		ls := strings.Split(f, "\n")
		if len(ls) > maxLines {
			ls = ls[:maxLines]
		}
		for i, l := range ls {
			l = strings.Map(func(r rune) rune {
				if r < ' ' || r == 0x7f || r == utf8.RuneError {
					return -1
				}
				return r
			}, strings.TrimRight(l, " "))
			if utf8.RuneCountInString(l) > maxCols {
				l = string([]rune(l)[:maxCols])
			}
			ls[i] = l
		}
		for len(ls) > 0 && strings.TrimSpace(ls[len(ls)-1]) == "" {
			ls = ls[:len(ls)-1]
		}
		if len(ls) == 0 {
			continue
		}
		for _, l := range ls {
			w = max(w, utf8.RuneCountInString(l))
		}
		h = max(h, len(ls))
		out = append(out, ls)
	}
	if len(out) < 2 {
		return nil
	}
	for i, ls := range out {
		for len(ls) < h {
			ls = append(ls, "")
		}
		for j, l := range ls {
			ls[j] = l + strings.Repeat(" ", w-utf8.RuneCountInString(l))
		}
		out[i] = ls
	}
	return out
}

// anim is the frames ready for the page: N frames of H lines, stacked; html/template escapes Body.
type anim struct {
	Body string
	N, H int
}

func animOf(frames [][]string) *anim {
	if len(frames) < 2 {
		return nil
	}
	var all []string
	for _, f := range frames {
		all = append(all, f...)
	}
	return &anim{Body: strings.Join(all, "\n"), N: len(frames), H: len(frames[0])}
}

// Style is the pre's custom properties (numbers only).
func (a *anim) Style() template.CSS {
	return template.CSS("--n:" + strconv.Itoa(a.N) + ";--h:" + strconv.Itoa(a.H))
}
