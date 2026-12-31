package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
)

// The outbox is how the lookout speaks first: in the container nobody reads voice.log, so what
// its say tool says also becomes one numbered note in outbox.jsonl, and whoever holds the token
// of /say fetches the notes with GET /outbox?after=<id> ([open.outbox], kind outbox).

const maxNotes = 200 // the outbox keeps the last maxNotes notes

type note struct {
	ID    int       `json:"id"`
	At    time.Time `json:"at"`
	Kind  msg.Kind  `json:"kind"`
	About string    `json:"about,omitempty"`
	Text  string    `json:"text"`
}

type outbox struct {
	mu   sync.Mutex
	path string
}

func (o *outbox) readLocked() []note {
	b, _ := os.ReadFile(o.path)
	var ns []note
	for _, l := range strings.Split(string(b), "\n") {
		var n note
		if json.Unmarshal([]byte(l), &n) == nil && n.ID > 0 {
			ns = append(ns, n)
		}
	}
	return ns
}

// add appends one note, its id one more than the last; the file is rewritten whole (capped).
func (o *outbox) add(t time.Time, kind msg.Kind, about, text string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	ns := o.readLocked()
	id := 1
	if len(ns) > 0 {
		id = ns[len(ns)-1].ID + 1
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	ns = append(ns, note{ID: id, At: t.UTC(), Kind: kind, About: flat(about), Text: flat(text)})
	ns = ns[max(0, len(ns)-maxNotes):]
	var b strings.Builder
	for _, n := range ns {
		j, _ := json.Marshal(n)
		b.Write(append(j, '\n'))
	}
	if err := os.WriteFile(o.path+".tmp", []byte(b.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(o.path+".tmp", o.path)
}

// line is a note as GET /outbox gives it: the id, a space, the carrier message on one line.
func (n note) line() string {
	m := msg.Format(msg.Message{Kind: n.Kind, From: name, About: n.About, Text: n.Text})
	return fmt.Sprintf("%d %s", n.ID, strings.Replace(m, "\n", " ", 1))
}

// outboxKind serves GET <path>?after=<id>: the notes after id, oldest first, one per line.
func outboxKind(o *outbox) open.Kind {
	return open.Kind{New: func(v open.Vessel) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != v.Open.Path {
				http.NotFound(w, r)
				return
			}
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			after, err := strconv.Atoi(r.URL.Query().Get("after"))
			if err != nil && r.URL.Query().Get("after") != "" {
				http.Error(w, "after is a note id", http.StatusBadRequest)
				return
			}
			o.mu.Lock()
			ns := o.readLocked()
			o.mu.Unlock()
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			for _, n := range ns {
				if n.ID > after {
					io.WriteString(w, n.line()+"\n")
				}
			}
		}), nil
	}}
}

// sayToOutbox makes the say tool among tools put what it said into o as well.
func sayToOutbox(tools []oar.Tool, o *outbox) {
	for i := range tools {
		if tools[i].Def.Name != "say" || o == nil {
			continue
		}
		said := tools[i].Run
		tools[i].Run = func(ctx context.Context, in json.RawMessage) (string, error) {
			out, err := said(ctx, in)
			if err != nil {
				return out, err
			}
			var s struct{ Kind, Text, About string }
			json.Unmarshal(in, &s)
			if err := o.add(time.Now(), vessel.VoiceKinds[s.Kind], s.About, s.Text); err != nil {
				log.Printf("outbox: %v", err)
			}
			return out, nil
		}
	}
}
