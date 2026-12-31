package open

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// Frame is what the frame needs to open a vessel.
type Frame struct {
	Dir      string
	Manifest vessel.Manifest
	Config   oar.Config          // the oar's configuration, given to the kinds
	Env      func(string) string // nil: os.Getenv
	// Record gets one line per request: time, open, outcome, size, duration (never content);
	// nil: the standard logger.
	Record func(line string)
	Now    func() time.Time // nil: time.Now
}

// Handler is the vessel's opens as its vessel.toml declares them, with GET /healthz; every
// path no open owns is 404. It does not start (an error) when an open cannot open: an unknown
// kind, a token variable that is not set, a kind's code that fails.
func (f Frame) Handler() (http.Handler, error) {
	opens, err := Read(f.Dir)
	if err != nil {
		return nil, err
	}
	if len(opens) == 0 {
		return nil, errors.New(`vessel.toml declares no opens (e.g. [open.say] kind = "say", token = "VESSEL_TOKEN")`)
	}
	return f.handler(opens)
}

// HandlerOf is Handler of opens a program declares itself (Parse of its own manifest text)
// instead of the vessel.toml in Dir: a host that is not a vessel folder (a tool's own server)
// opens through the same frame, guard and /healthz.
func (f Frame) HandlerOf(opens []Open) (http.Handler, error) {
	if len(opens) == 0 {
		return nil, errors.New("no opens declared")
	}
	return f.handler(opens)
}

func (f Frame) handler(opens []Open) (http.Handler, error) {
	env, now := f.Env, f.Now
	if env == nil {
		env = os.Getenv
	}
	if now == nil {
		now = time.Now
	}
	h := &host{record: f.Record, now: now}
	if h.record == nil {
		h.record = func(l string) { log.Print(l) }
	}
	for _, o := range opens {
		k, ok := lookup(o.Kind)
		if !ok || k.New == nil {
			return nil, fmt.Errorf("[open.%s]: no code for the kind %q in this program (it has: %s)", o.Name, o.Kind, strings.Join(Kinds(), ", "))
		}
		g := &gate{Open: o, kind: k}
		if !o.Public {
			t := env(o.Token)
			if strings.TrimSpace(t) == "" {
				return nil, fmt.Errorf("[open.%s]: its token is not set (the environment variable %q)", o.Name, o.Token)
			}
			g.token = sha256.Sum256([]byte(t))
		}
		var err error
		if g.next, err = k.New(Vessel{Dir: f.Dir, Manifest: f.Manifest, Config: f.Config, Env: env, Open: o}); err != nil {
			return nil, fmt.Errorf("[open.%s]: %w", o.Name, err)
		}
		h.gates = append(h.gates, g)
	}
	return h, nil
}

// host is the frame's handler.
type host struct {
	gates  []*gate
	record func(string)
	now    func() time.Time
}

// gate is one open behind its guard.
type gate struct {
	Open
	kind  Kind
	next  http.Handler
	token [32]byte

	mu      sync.Mutex
	period  time.Time // the rate's current period started
	counted int
}

// owns says whether the open's path is a prefix of path, at a / (the path "/" owns everything).
func owns(prefix, path string) bool {
	if prefix == "/" {
		return true
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// route is the open that owns path: the longest prefix wins.
func (h *host) route(path string) *gate {
	var best *gate
	for _, g := range h.gates {
		if owns(g.Path, path) && (best == nil || len(g.Path) > len(best.Path)) {
			best = g
		}
	}
	return best
}

func (h *host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/healthz" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		io.WriteString(w, "ok\n")
		return
	}
	g := h.route(r.URL.Path)
	if g == nil {
		http.NotFound(w, r)
		return
	}
	start := h.now()
	rec := &recorder{ResponseWriter: w}
	g.serve(rec, r, start)
	h.record(fmt.Sprintf("open=%s outcome=%d size=%d took=%s", g.Name, cmp.Or(rec.code, http.StatusOK), max(r.ContentLength, 0), h.now().Sub(start).Round(time.Millisecond)))
}

func (g *gate) serve(w http.ResponseWriter, r *http.Request, now time.Time) {
	if !g.Public && !g.authorized(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	l := g.Limits
	if l.Size > 0 {
		if r.ContentLength > l.Size {
			g.limited(w, r, "size")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, l.Size)
	}
	if l.Rate > 0 && !g.allow(now) {
		g.limited(w, r, "rate")
		return
	}
	if l.Time > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), l.Time)
		defer cancel()
		r = r.WithContext(ctx)
	}
	g.next.ServeHTTP(w, r)
}

func (g *gate) authorized(r *http.Request) bool {
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || got == "" {
		return false
	}
	h := sha256.Sum256([]byte(got))
	return subtle.ConstantTimeCompare(h[:], g.token[:]) == 1
}

// allow counts a request in the rate's period (a fixed period of Per).
func (g *gate) allow(now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Sub(g.period) >= g.Limits.Per {
		g.period, g.counted = now, 0
	}
	if g.counted >= g.Limits.Rate {
		return false
	}
	g.counted++
	return true
}

func (g *gate) limited(w http.ResponseWriter, r *http.Request, why string) {
	if g.kind.Limited != nil {
		g.kind.Limited(w, r, why)
		return
	}
	switch why {
	case "size":
		http.Error(w, "that is more than this place takes", http.StatusRequestEntityTooLarge)
	case "rate":
		w.Header().Set("Retry-After", "60")
		http.Error(w, "busy just now; try again in a little while", http.StatusTooManyRequests)
	default:
		http.Error(w, "that took too long; try again in a little while", http.StatusServiceUnavailable)
	}
}

// recorder keeps the status of a response; it flushes and hijacks through.
type recorder struct {
	http.ResponseWriter
	code int
}

func (r *recorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	if r.code == 0 {
		r.code = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *recorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := r.ResponseWriter.(http.Hijacker); ok {
		return hj.Hijack()
	}
	return nil, nil, errors.New("not hijackable")
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// Options say where and how to listen.
type Options struct {
	Addr string // e.g. ":8080"
	// CertFile and KeyFile are the TLS certificate and its private key (PEM files); none:
	// plain HTTP, for an ingress that ends TLS.
	CertFile, KeyFile string
	// Ready, when set, is told the address it listens on (tests listen on ":0").
	Ready func(addr string)
}

// Serve serves h until ctx ends (then shuts down within 5 seconds).
func Serve(ctx context.Context, h http.Handler, o Options) error {
	if (o.CertFile == "") != (o.KeyFile == "") {
		return errors.New("serve: TLS needs both --cert and --key")
	}
	// a stream (Follow) ends when the shutdown begins; other requests get its 5 seconds
	closing := make(chan struct{})
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second}
	srv.BaseContext = func(net.Listener) context.Context {
		return context.WithValue(context.Background(), closingKey{}, closing)
	}
	srv.RegisterOnShutdown(func() { close(closing) })
	ln, err := net.Listen("tcp", o.Addr)
	if err != nil {
		return err
	}
	if o.Ready != nil {
		o.Ready(ln.Addr().String())
	}
	stopped := context.AfterFunc(ctx, func() {
		sh, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		srv.Shutdown(sh)
	})
	defer stopped()
	if o.CertFile != "" {
		err = srv.ServeTLS(ln, o.CertFile, o.KeyFile)
	} else {
		err = srv.Serve(ln)
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
