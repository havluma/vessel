package runner

// The page ([window] in vessel.toml): a small private chat page a live harbor opens for its
// person, for a phone. It listens on a loopback address only; `tailscale serve` in front of it ends
// https and names who asks (Tailscale-User-Login): one login gets in. GET / is the page (page/),
// GET /events the conversation as Server-Sent Events, POST /say the person's words.
//
// The conversation is the person's lines and the tells to the person, no other voice line, from
// this home's voice and each sibling's mirror (run/mirror/<home>.log). Those files only grow (a
// mirror is a whole copy of a voice that does), so the id of an event is where the reader then
// stands in each of them (pagePlace), and a reader goes on from it, also after a restart.

import (
	"bytes"
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
)

const (
	phoneAbout = "phone"          // the About of the person's words that came by the page
	pageLast   = 50               // how many lines a new reader begins with
	pageBody   = 16 << 10         // the largest body of a POST
	pageTwin   = 10 * time.Second // the same words in two homes within it are one line
	pageBeat   = 20 * time.Second // a quiet stream says at least this often that it lives
	pageIDs    = "page.ids"       // in run/: the ids of the words taken, one a line
)

// pageRetry is how long after a failure the page tries to open again.
var pageRetry = time.Minute

//go:embed page
var pageFiles embed.FS

// pageTypes are the page's files and their types (the system's own table may lack or change them).
var pageTypes = map[string]string{
	"index.html": "text/html; charset=utf-8", "page.css": "text/css; charset=utf-8", "page.js": "text/javascript; charset=utf-8",
	"icon.svg": "image/svg+xml", "manifest.webmanifest": "application/manifest+json",
}

// openPage opens the page of the vessel in dir when its manifest has a [window], until ctx ends or
// stop is called. What keeps it shut is one log line; the vessel lives on.
func (a *app) openPage(ctx context.Context, dir string) (stop func()) {
	m, err := vessel.Read(dir)
	if err != nil || m.Window == (vessel.Window{}) {
		return func() {}
	}
	say := func(what string) { fmt.Fprintf(a.out, "%s page %s\n", time.Now().Format("15:04:05"), what) }
	if at, err := netip.ParseAddrPort(m.Window.Addr); err != nil || !at.Addr().IsLoopback() {
		say(fmt.Sprintf("not open: [window] addr %q is not a loopback address (like 127.0.0.1:8377)", m.Window.Addr))
		return func() {}
	}
	if strings.TrimSpace(m.Window.Login) == "" {
		say("not open: [window] login is not set")
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	h, done := newPage(ctx, dir, m), make(chan struct{})
	go func() {
		defer close(done)
		for told := ""; ; {
			err := open.Serve(ctx, h, open.Options{Addr: m.Window.Addr, Ready: func(at string) {
				say("open at http://" + at)
				if a.ready != nil {
					a.ready(at)
				}
			}})
			if why := fmt.Sprint(err); ctx.Err() == nil && why != told {
				say("not open, tried again each minute: " + why)
				told = why
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(pageRetry):
			}
		}
	}()
	return func() { cancel(); <-done }
}

// page serves one vessel's page.
type page struct {
	ctx        context.Context // streams end with it
	dir, voice string
	login      string
	mux        *http.ServeMux
	sayMu, mu  sync.Mutex // one POST /say at a time; mu: what follows
	homes      map[string]*pageHome
	twins      map[string][]*pageTwins // by text
}

// pageHome is what was read of one home's voice ("": this home's, else a mirror's name).
type pageHome struct {
	size  int64 // whole lines read up to here
	lines []pageLine
}

// pageLine is one line of the conversation; end is where it ends in its file.
type pageLine struct {
	end   int64
	time  time.Time
	me    bool // the person's
	text  string
	twins *pageTwins // the person's: the same words in each home
}

// pageTwins are the same words of the person in several homes: where their line ends in each.
type pageTwins struct {
	time time.Time
	ends map[string]int64
}

// pagePlace is where a reader stands: the end of the last line it passed in each home's file, and
// the time of the latest line passed.
type pagePlace struct {
	time int64
	ends map[string]int64
}

func (p pagePlace) String() string {
	q := url.Values{}
	for home, end := range p.ends {
		q.Set(home, strconv.FormatInt(end, 10))
	}
	return strconv.FormatInt(p.time, 10) + "?" + q.Encode()
}

// placeOf reads an event's id; ok is false for none.
func placeOf(id string) (p pagePlace, ok bool) {
	p.ends = map[string]int64{}
	at, ends, _ := strings.Cut(id, "?")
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

func newPage(ctx context.Context, dir string, m vessel.Manifest) *page {
	p := &page{ctx: ctx, dir: dir, voice: m.VoiceFile(dir), login: m.Window.Login, mux: http.NewServeMux()}
	p.forget()
	for name, kind := range pageTypes {
		b, _ := pageFiles.ReadFile("page/" + name)
		path := "/" + name
		if name == "index.html" {
			path = "/{$}"
		}
		p.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(b)
		})
	}
	p.mux.HandleFunc("GET /events", p.events)
	p.mux.HandleFunc("POST /say", p.say)
	return p
}

// ServeHTTP is the guard, before anything else: who asks, by which host and, for a POST, from which
// page. The host and origin keep other sites in the person's browser out (DNS rebinding, a
// cross-site POST).
func (p *page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p.login == "" || r.Header.Get("Tailscale-User-Login") != p.login || !pageHost(r.Host) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodPost {
		if from, err := url.Parse(r.Header.Get("Origin")); err != nil || from.Host == "" || !strings.EqualFold(from.Host, r.Host) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, pageBody)
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Set("Cache-Control", "no-store")
	p.mux.ServeHTTP(w, r)
}

// pageHost: host (with or without a port) is this machine's loopback or a name in a tailnet.
func pageHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	ip, err := netip.ParseAddr(host)
	return host == "localhost" || strings.HasSuffix(host, ".ts.net") || err == nil && ip.IsLoopback()
}

// pageID is an id a page gives the words it sends (a uuid).
var pageID = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)

// say takes the person's words, {"id", "text"}; an id it has taken before (a phone that tries
// again) is answered the same, and nothing more.
func (p *page) say(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID, Text string }
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		code := http.StatusBadRequest
		if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
			code = http.StatusRequestEntityTooLarge
		}
		w.WriteHeader(code)
		return
	}
	if !pageID.MatchString(in.ID) || strings.TrimSpace(in.Text) == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	p.sayMu.Lock()
	defer p.sayMu.Unlock()
	path := filepath.Join(p.dir, "run", pageIDs)
	if b, _ := os.ReadFile(path); !slices.Contains(strings.Split(string(b), "\n"), in.ID) {
		if _, err := appendWordsAt(time.Now(), phoneAbout, p.dir, "words", in.Text, ""); err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		appendLine(path, in.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// events streams the conversation from after Last-Event-ID (or ?after=), else from its last lines.
func (p *page) events(w http.ResponseWriter, r *http.Request) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{}) // the server's read limit is for a request, not for a stream
	w.Header().Set("Content-Type", "text/event-stream")
	at, resumed := placeOf(cmp.Or(r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")))
	_, _ = io.WriteString(w, "retry: 2000\n\n")
	for wrote := time.Now(); ; {
		out := p.since(&at)
		if !resumed { // a new reader
			out, resumed = out[max(0, len(out)-pageLast):], true
		}
		for _, e := range out {
			_, _ = io.WriteString(w, e)
		}
		if time.Since(wrote) >= pageBeat {
			_, _ = io.WriteString(w, "event: beat\ndata: 1\n\n")
			wrote = time.Now()
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-p.ctx.Done():
			return
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// since are the events of the lines after at, merged by time (in each home's own order), and moves
// at past them. The person's words that at passed in another home are passed, not said again.
func (p *page) since(at *pagePlace) (out []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.look()
	left := map[string][]pageLine{}
	for home, h := range p.homes {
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
			b, _ := json.Marshal(map[string]any{"me": l.me, "time": l.time.UnixMilli(), "text": l.text})
			out = append(out, fmt.Sprintf("id: %s\ndata: %s\n\n", at, b))
		}
	}
}

// forget drops what was read.
func (p *page) forget() {
	p.homes, p.twins = map[string]*pageHome{}, map[string][]*pageTwins{}
}

// look reads what is new in this home's voice and the mirrors. A file that got smaller was
// replaced: all are read anew.
func (p *page) look() {
	files := map[string]string{"": p.voice}
	mirrors, _ := filepath.Glob(mirrorOf(p.dir, "*"))
	for _, f := range mirrors {
		files[strings.TrimSuffix(filepath.Base(f), ".log")] = f
	}
	for home, f := range files {
		if st, err := os.Stat(f); err == nil && p.homes[home] != nil && st.Size() < p.homes[home].size {
			p.forget()
			break
		}
	}
	for home, f := range files {
		h := p.homes[home]
		if h == nil {
			h = &pageHome{}
			p.homes[home] = h
		}
		for _, l := range bytes.SplitAfter(newIn(f, h.size), []byte("\n")) {
			h.size += int64(len(l))
			if v, ok := msg.ParseVoice(string(l)); ok && inConversation(v) {
				pl := pageLine{end: h.size, time: v.Time, me: isPerson(v.From), text: v.Text}
				if pl.me {
					pl.twins = p.twin(home, pl)
				}
				h.lines = append(h.lines, pl)
			}
		}
	}
}

// inConversation: v is between the person and the harbor: his line, or a tell to him. Nothing
// else of a voice leaves by the page.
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
func (p *page) twin(home string, l pageLine) *pageTwins {
	for _, t := range p.twins[l.text] {
		if _, has := t.ends[home]; !has && l.time.Sub(t.time).Abs() <= pageTwin {
			t.ends[home] = l.end
			return t
		}
	}
	t := &pageTwins{l.time, map[string]int64{home: l.end}}
	p.twins[l.text] = append(p.twins[l.text], t)
	return t
}
