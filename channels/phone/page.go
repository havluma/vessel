package main

import (
	"bufio"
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
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	pageLast = "50"     // how many lines a new reader begins with
	pageBody = 16 << 10 // the largest body of a POST
)

// pageDead: a follow that says nothing for so long is dead (it says {} each 10 s).
var pageDead = 30 * time.Second

//go:embed page
var pageFiles embed.FS

// pageTypes are the page's files and their types (the system's own table may lack or change them).
var pageTypes = map[string]string{
	"index.html": "text/html; charset=utf-8", "page.css": "text/css; charset=utf-8", "page.js": "text/javascript; charset=utf-8",
	"icon.svg": "image/svg+xml", "manifest.webmanifest": "application/manifest+json",
}

// page serves one vessel's page: GET / is the page (page/), GET /events the conversation as
// Server-Sent Events, POST /say the person's words.
type page struct {
	ctx         context.Context // streams end with it
	dir, vessel string          // the vessel's folder, and the vessel command
	login       string
	log         io.Writer
	mux         *http.ServeMux
}

func newPage(ctx context.Context, dir, login, vessel string, log io.Writer) *page {
	p := &page{ctx: ctx, dir: dir, vessel: vessel, login: login, log: log, mux: http.NewServeMux()}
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

// say gives the vessel the person's words, {"id", "text"}; an id it has taken before (a phone that
// tries again) is answered the same, and nothing more.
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
	// a phone that goes away does not stop it halfway
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, p.vessel, "append", "--via", "phone", "--key", in.ID, "--file", "-", p.dir, "words")
	c.Stdin = strings.NewReader(in.Text)
	if err := c.Run(); err != nil {
		fmt.Fprintln(p.log, "phone: vessel append:", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// events streams the conversation from after Last-Event-ID (or ?after=), else from its last lines:
// a vessel follow of its own, that ends with the stream. When the follow ends or goes silent
// the stream ends, and the page opens the next from the last line it has.
func (p *page) events(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(p.ctx, cancel)()
	args := []string{"follow", "--talk", "--last", pageLast}
	if after := cmp.Or(r.Header.Get("Last-Event-ID"), r.URL.Query().Get("after")); after != "" {
		args = append(args, "--after", after)
	}
	c := exec.CommandContext(ctx, p.vessel, append(args, p.dir)...)
	out, err := c.StdoutPipe()
	if err == nil {
		err = c.Start()
	}
	if err != nil {
		fmt.Fprintln(p.log, "phone: vessel follow:", err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	lines := bufio.NewReader(out)
	dead := time.AfterFunc(pageDead, cancel)
	defer dead.Stop()
	line, err := lines.ReadBytes('\n') // the first comes at once
	if err == nil {
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Time{}) // the server's read limit is for a request, not for a stream
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "retry: 2000\n\n")
		for ; err == nil; line, err = lines.ReadBytes('\n') {
			dead.Reset(pageDead)
			var l struct{ Place string }
			if json.Unmarshal(line, &l) != nil {
				continue
			}
			if l.Place == "" {
				_, _ = io.WriteString(w, "event: beat\ndata: 1\n\n")
			} else {
				_, _ = fmt.Fprintf(w, "id: %s\ndata: %s\n", l.Place, line)
			}
			if lines.Buffered() == 0 && rc.Flush() != nil {
				break
			}
		}
	}
	alone := ctx.Err() == nil && err != nil // it ended by itself
	cancel()
	if err := c.Wait(); alone {
		fmt.Fprintln(p.log, "phone: vessel follow ended:", err)
	}
	if w.Header().Get("Content-Type") == "" {
		w.WriteHeader(http.StatusBadGateway)
	}
}
