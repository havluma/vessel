package runner

// The door out for a channel: vessel follow --talk. It gives only the conversation with the person,
// his lines and the tells to him, no other voice line, from this home's voice and each sibling's
// mirror (run/mirror/<home>.log). Those files only grow (a mirror is a whole copy of a voice that
// does), so the place of a line is where its reader then stands in each of them (talkPlace), and a
// reader goes on from it, also after a restart.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
)

const (
	talkTwin = 10 * time.Second // the same words in two homes within it are one line
	talkBeat = 10 * time.Second // the follow says at least this often that it lives
)

// talkSaid is one line of follow --talk.
type talkSaid struct {
	Place string `json:"place"`
	Me    bool   `json:"me"`   // the person's
	Time  int64  `json:"time"` // Unix milliseconds
	Text  string `json:"text"`
	Via   string `json:"via"` // the channel his words came by ("": his console)
}

// talk is the conversation of the vessel in dir, as read so far.
type talk struct {
	dir, voice string
	homes      map[string]*talkHome
	twins      map[string][]*talkTwins // by text
}

// talkHome is what was read of one home's voice ("": this home's, else a mirror's name).
type talkHome struct {
	size  int64 // whole lines read up to here
	lines []talkLine
}

// talkLine is one line of the conversation; end is where it ends in its file.
type talkLine struct {
	end   int64
	time  time.Time
	me    bool // the person's
	text  string
	via   string
	twins *talkTwins // the person's: the same words in each home
}

// talkTwins are the same words of the person in several homes: where their line ends in each.
type talkTwins struct {
	time time.Time
	ends map[string]int64
}

// talkPlace is where a reader stands: the end of the last line it passed in each home's file, and
// the time of the latest line passed.
type talkPlace struct {
	time int64
	ends map[string]int64
}

func (p talkPlace) String() string {
	q := url.Values{}
	for home, end := range p.ends {
		q.Set(home, strconv.FormatInt(end, 10))
	}
	return strconv.FormatInt(p.time, 10) + "?" + q.Encode()
}

// placeOf reads a line's place; ok is false for none.
func placeOf(s string) (p talkPlace, ok bool) {
	p.ends = map[string]int64{}
	at, ends, _ := strings.Cut(s, "?")
	q, qerr := url.ParseQuery(ends)
	t, err := strconv.ParseInt(at, 10, 64)
	if err != nil || qerr != nil {
		return p, false
	}
	p.time = t
	for home := range q {
		p.ends[home], _ = strconv.ParseInt(q.Get(home), 10, 64)
	}
	return p, true
}

func newTalk(dir, voice string) *talk {
	t := &talk{dir: dir, voice: voice}
	t.forget()
	return t
}

// follow writes the conversation to w, one JSON object a line, from after the place after, else (none,
// or not a place) its last n lines (0: all), then each new line, until ctx ends or w fails. An
// empty object {} comes once w has all there is, then every talkBeat: a reader that hears nothing for
// longer knows the follow is dead, and a follow whose reader is gone fails to write it and ends.
func (t *talk) follow(ctx context.Context, after string, last int, w io.Writer, every time.Duration) error {
	at, resumed := placeOf(after)
	for beat := (time.Time{}); ; {
		out := t.since(&at)
		if !resumed { // a new reader
			if last > 0 {
				out = out[max(0, len(out)-last):]
			}
			resumed = true
		}
		if time.Since(beat) >= talkBeat {
			out, beat = append(out, "{}"), time.Now()
		}
		if len(out) > 0 {
			if _, err := io.WriteString(w, strings.Join(out, "\n")+"\n"); err != nil {
				return nil // the reader went away
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// since are the lines after at (talkSaid, as JSON), merged by time (in each home's own order), and moves
// at past them. The person's words that at passed in another home are passed, not said again.
func (t *talk) since(at *talkPlace) (out []string) {
	t.look()
	left := map[string][]talkLine{}
	for home, h := range t.homes {
		end, known := at.ends[home]
		i := sort.Search(len(h.lines), func(i int) bool { return h.lines[i].end > end })
		if !known || end > h.size { // a home new to this reader, or its file was replaced: what is later than what it saw
			for i = 0; i < len(h.lines) && h.lines[i].time.Unix() < at.time; i++ {
			}
			at.ends[home] = 0
			if i > 0 {
				at.ends[home] = h.lines[i-1].end
			}
		}
		left[home] = h.lines[i:]
	}
	for {
		next := ""
		for home, ls := range left { // the earliest; at the same time this home's own, then by name
			if len(ls) == 0 {
				continue
			}
			if n := left[next]; len(n) == 0 || ls[0].time.Before(n[0].time) || ls[0].time.Equal(n[0].time) && home < next {
				next = home
			}
		}
		if len(left[next]) == 0 {
			return out
		}
		l := left[next][0]
		left[next] = left[next][1:]
		said := false
		if l.twins != nil {
			for home, end := range l.twins.ends {
				said = said || end <= at.ends[home]
			}
		}
		at.ends[next], at.time = l.end, max(at.time, l.time.Unix())
		if !said {
			b, _ := json.Marshal(talkSaid{at.String(), l.me, l.time.UnixMilli(), l.text, l.via})
			out = append(out, string(b))
		}
	}
}

// forget drops what was read.
func (t *talk) forget() {
	t.homes, t.twins = map[string]*talkHome{}, map[string][]*talkTwins{}
}

// look reads what is new in this home's voice and the mirrors. A file that got smaller was
// replaced: all are read anew.
func (t *talk) look() {
	files := map[string]string{"": t.voice}
	mirrors, _ := filepath.Glob(mirrorOf(t.dir, "*"))
	for _, f := range mirrors {
		files[strings.TrimSuffix(filepath.Base(f), ".log")] = f
	}
	for home, f := range files {
		if st, err := os.Stat(f); err == nil && t.homes[home] != nil && st.Size() < t.homes[home].size {
			t.forget()
			break
		}
	}
	for home, f := range files {
		h := t.homes[home]
		if h == nil {
			h = &talkHome{}
			t.homes[home] = h
		}
		for _, l := range bytes.SplitAfter(newIn(f, h.size), []byte("\n")) {
			h.size += int64(len(l))
			if v, ok := msg.ParseVoice(string(l)); ok && inConversation(v) {
				tl := talkLine{end: h.size, time: v.Time, me: isPerson(v.From), text: v.Text}
				if tl.me {
					tl.via, _ = viaOf(v)
					tl.twins = t.twin(home, tl)
				}
				h.lines = append(h.lines, tl)
			}
		}
	}
}

// inConversation: v is between the person and the harbor: his line, or a tell to him. Nothing
// else of a voice goes to a channel.
func inConversation(v msg.Voice) bool {
	return isPerson(v.From) && v.Kind != msg.Words || v.Kind == msg.Tell && isPerson(v.To)
}

// newIn is the whole lines in the file at path from offset off (none when it did not grow).
func newIn(path string, off int64) []byte {
	if st, err := os.Stat(path); err != nil || st.Size() <= off {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	b, _ := io.ReadAll(io.NewSectionReader(f, off, 1<<40))
	return b[:bytes.LastIndexByte(b, '\n')+1]
}

// twin joins the person's line l of home to the same words in the other homes (each line once).
func (t *talk) twin(home string, l talkLine) *talkTwins {
	for _, tw := range t.twins[l.text] {
		if _, has := tw.ends[home]; !has && l.time.Sub(tw.time).Abs() <= talkTwin {
			tw.ends[home] = l.end
			return tw
		}
	}
	tw := &talkTwins{l.time, map[string]int64{home: l.end}}
	t.twins[l.text] = append(t.twins[l.text], tw)
	return tw
}
