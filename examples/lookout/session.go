package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
)

// logTokens writes one line per turn with the tokens its model calls used, so the spend can
// be read from the container log.
func logTokens(u oar.Usage) {
	log.Printf("tokens: input %d, output %d, cache_read %d, cache_write %d", u.In, u.Out, u.CacheRead, u.CacheWrite)
}

// session is open.Session (a fresh oar conversation per message, the vessel's tools and intro)
// with one change: its remember tool writes memory.md through mem, under the one lock the
// issue filer also takes, and keeps the filer's lines; and its say tool also fills the outbox ob.
func session(dir string, base oar.Config, mem *memory, ob *outbox) open.Runner {
	return func(ctx context.Context, line string) (string, error) {
		m, err := vessel.Read(dir)
		if err != nil {
			return "", err
		}
		cfg := base
		cfg.Dir, cfg.NoKeep, cfg.Intro = dir, true, vessel.Intro(dir, m)
		tools := vessel.Tools(dir, m, oar.Tools(oar.Guard{Root: dir, Secrets: base.Secrets}, base.Env, nil), nil)
		for i := range tools {
			if tools[i].Def.Name == "remember" {
				tools[i].Run = func(_ context.Context, in json.RawMessage) (string, error) {
					var r struct{ Text string }
					if err := json.Unmarshal(in, &r); err != nil || len(r.Text) > 16<<10 {
						return "", errors.New("remember needs a text of at most 16 KB")
					}
					return "remembered", mem.remember(r.Text)
				}
			}
		}
		sayToOutbox(tools, ob)
		cfg.Tools = append(append([]oar.Tool(nil), base.Tools...), tools...)
		sess, err := oar.Open(ctx, cfg)
		if err != nil {
			return "", fmt.Errorf("oar: %w", err)
		}
		answer, err := sess.Turn(ctx, line, nil, nil)
		logTokens(sess.Usage())
		if err != nil {
			return "", fmt.Errorf("oar: %w", err)
		}
		return strings.TrimSpace(answer), nil
	}
}
