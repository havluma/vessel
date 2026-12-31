package open

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// SayTime is the most one message to say may take when the open's limits give no time.
const SayTime = 4 * time.Minute

const sayMaxBody = 16 << 10

// Runner answers one message (one line) with the vessel's reply.
type Runner func(ctx context.Context, line string) (string, error)

// Session is the Runner of the vessel in dir with the oar in this process: each message is a
// fresh session (its memory is in its files), with the vessel's tools and intro, the manifest
// read again each time. base is the oar's configuration (model, credentials, Client); Dir,
// Intro, NoKeep and the vessel's tools are set here.
func Session(dir string, base oar.Config) Runner {
	return func(ctx context.Context, line string) (string, error) {
		m, err := vessel.Read(dir)
		if err != nil {
			return "", err
		}
		cfg := base
		cfg.Dir, cfg.NoKeep, cfg.Intro = dir, true, vessel.Intro(dir, m)
		cfg.Tools = append(append([]oar.Tool(nil), base.Tools...),
			vessel.Tools(dir, m, oar.Tools(oar.Guard{Root: dir, Secrets: base.Secrets}, base.Env, nil), nil)...)
		sess, err := oar.Open(ctx, cfg)
		if err != nil {
			return "", fmt.Errorf("oar: %w", err)
		}
		answer, err := sess.Turn(ctx, line, nil, nil)
		if err != nil {
			return "", fmt.Errorf("oar: %w", err)
		}
		return strings.TrimSpace(answer), nil
	}
}

// Say is the kind say: POST at the open's path, a carrier message in ("[<kind> from <who> ·
// <about>]" then text), the vessel's reply out in the same shape, one message at a time (the
// vessel keeps one memory). run answers; nil: Session, the oar in this process. When it cannot
// answer, or a limit stops it, the reply is an unsure message, never silence.
func Say(run Runner) Kind {
	return Kind{
		New: func(v Vessel) (http.Handler, error) {
			r := run
			if r == nil {
				r = Session(v.Dir, v.Config)
			}
			limit := v.Open.Limits.Time
			if limit <= 0 {
				limit = SayTime
			}
			return &sayer{name: v.Manifest.Name, path: v.Open.Path, run: r, limit: limit}, nil
		},
		Limited: func(w http.ResponseWriter, r *http.Request, why string) {
			code := map[string]int{"size": http.StatusRequestEntityTooLarge, "rate": http.StatusTooManyRequests}[why]
			if why == "rate" {
				w.Header().Set("Retry-After", "60")
			}
			unsure(w, cmpInt(code, http.StatusServiceUnavailable), "", "", "", "Not now: "+map[string]string{
				"size": "that message is longer than I take.", "rate": "too many messages just now; try again in a little while.",
			}[why])
		},
	}
}

func cmpInt(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

type sayer struct {
	name, path string
	run        Runner
	limit      time.Duration
	mu         sync.Mutex // one message at a time
}

func (s *sayer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != s.path {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sayMaxBody))
	if err != nil {
		unsure(w, http.StatusRequestEntityTooLarge, s.name, "", "", "Not now: that message is longer than I take.")
		return
	}
	in, _ := msg.Parse(string(body))
	if in.Text == "" && in.About == "" {
		http.Error(w, "empty message", http.StatusBadRequest)
		return
	}
	who := in.From
	if who == "" {
		who = "someone"
	}
	// the vessel's runner takes one line per message
	line := fmt.Sprintf("(%s from %s", in.Kind, who)
	if in.About != "" {
		line += " · " + in.About
	}
	line = strings.Join(strings.Fields(line+") "+in.Text), " ")

	s.mu.Lock()
	ctx, cancel := context.WithTimeout(r.Context(), s.limit)
	reply, err := s.run(ctx, line)
	cancel()
	s.mu.Unlock()
	if err != nil {
		log.Printf("say: %v", err)
		unsure(w, http.StatusBadGateway, s.name, in.From, in.About, "I could not answer just now.")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.WriteString(w, msg.Format(msg.Message{Kind: msg.Tell, From: s.name, To: in.From, About: in.About, Text: reply})+"\n")
}

func unsure(w http.ResponseWriter, code int, from, to, about, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(code)
	io.WriteString(w, msg.Format(msg.Message{Kind: msg.Unsure, From: from, To: to, About: about, Text: text})+"\n")
}
