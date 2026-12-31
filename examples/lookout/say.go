package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel/open"
)

// concurrentSay is the kind say of package open, without its one-message-at-a-time lock: the
// lookout must answer always, also while the watcher looks and while another message is being
// answered. Each message is its own oar conversation; they share the folder (the watch log is
// written under its own lock, the runner writes memory and voice).
func concurrentSay(run open.Runner) open.Kind {
	k := open.Say(run) // its Limited (size, rate) is kept
	k.New = func(v open.Vessel) (http.Handler, error) {
		r := run
		if r == nil {
			r = open.Session(v.Dir, v.Config)
		}
		limit := v.Open.Limits.Time
		if limit <= 0 {
			limit = open.SayTime
		}
		return &sayer{name: v.Manifest.Name, path: v.Open.Path, run: r, limit: limit}, nil
	}
	return k
}

type sayer struct {
	name, path string
	run        open.Runner
	limit      time.Duration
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
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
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
	line := fmt.Sprintf("(%s from %s", in.Kind, who)
	if in.About != "" {
		line += " · " + in.About
	}
	line = strings.Join(strings.Fields(line+") "+in.Text), " ")

	ctx, cancel := context.WithTimeout(r.Context(), s.limit)
	reply, err := s.run(ctx, line)
	cancel()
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
