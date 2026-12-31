package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/havluma/vessel/open"
)

// memMark starts the part of memory.md the issue filer keeps: one JSON object per line, per
// signature. Above it are the vessel's own words (its remember tool replaces only those).
const memMark = "<!-- lookout issues: kept by the watcher, one line per signature; do not edit -->"

// issueMem is what the filer remembers of one signature: its issue, when it last commented and
// with what count. Never message text.
type issueMem struct {
	Key            string    `json:"key"`
	Repo           string    `json:"repo,omitempty"`
	Number         int       `json:"number,omitempty"`
	FirstUtc       time.Time `json:"firstUtc"`
	LastUtc        time.Time `json:"lastUtc"`
	LastCommentUtc time.Time `json:"lastCommentUtc"`
	LastCount      int       `json:"lastCount,omitempty"` // the count last written to the issue
}

// memory is memory.md. Every write goes through its one mutex: the /say conversations (the
// remember tool) and the watch loop (the issue filer) run in parallel. path "": kept in this
// process only.
type memory struct {
	mu   sync.Mutex
	path string
	text string // when path is ""

	// talk keeps the vessel's talks about memory.md apart: the /say talks share it (they may
	// run together), a watch round's talk has it alone, so a round and a say never rewrite
	// memory.md in the same breath. mu above still guards each single write.
	talk sync.RWMutex
}

// shared is run for a /say talk: alongside other says, never alongside a round.
func (m *memory) shared(run open.Runner) open.Runner {
	return func(ctx context.Context, line string) (string, error) {
		m.talk.RLock()
		defer m.talk.RUnlock()
		return run(ctx, line)
	}
}

// alone is run for a round's talk: no say runs meanwhile.
func (m *memory) alone(run open.Runner) open.Runner {
	return func(ctx context.Context, line string) (string, error) {
		m.talk.Lock()
		defer m.talk.Unlock()
		return run(ctx, line)
	}
}

func (m *memory) readLocked() string {
	if m.path == "" {
		return m.text
	}
	b, _ := os.ReadFile(m.path)
	return string(b)
}

func (m *memory) writeLocked(s string) error {
	if m.path == "" {
		m.text = s
		return nil
	}
	tmp := m.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(s), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

// splitMem parses memory.md into the vessel's words and the filer's lines.
func splitMem(s string) (string, map[string]issueMem) {
	words, rest, _ := strings.Cut(s, memMark)
	out := map[string]issueMem{}
	sc := bufio.NewScanner(strings.NewReader(rest))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var e issueMem
		if line := strings.TrimSpace(sc.Text()); line != "" && json.Unmarshal([]byte(line), &e) == nil && e.Key != "" {
			out[e.Key] = e
		}
	}
	return strings.TrimSpace(words), out
}

func joinMem(words string, issues map[string]issueMem) string {
	s := strings.TrimSpace(words) + "\n"
	if len(issues) == 0 {
		return s
	}
	keys := make([]string, 0, len(issues))
	for k := range issues {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	s += "\n" + memMark + "\n"
	for _, k := range keys {
		b, _ := json.Marshal(issues[k])
		s += string(b) + "\n"
	}
	return s
}

// remember replaces the vessel's own words; the filer's lines stay.
func (m *memory) remember(text string) error {
	text, _, _ = strings.Cut(text, memMark) // a copy of the filer's part is not the vessel's to write
	m.mu.Lock()
	defer m.mu.Unlock()
	_, issues := splitMem(m.readLocked())
	return m.writeLocked(joinMem(text, issues))
}

// issues changes the filer's lines under the lock: fn gets them and may change them.
func (m *memory) issues(fn func(map[string]issueMem)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	words, issues := splitMem(m.readLocked())
	fn(issues)
	return m.writeLocked(joinMem(words, issues))
}
