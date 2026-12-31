package runner

// The person lane: the person's words that come while a harbor's main turn runs take a turn of their own at
// once, beside it. That turn has its own history (run/<person>.jsonl, never run/conversation.jsonl) and
// its own turn folder (run/<person>-turn; <person> is personSlug of [vessel] person); when it ends, one digest line goes to the main inbox, so the
// main thread learns what was said. One lane turn at a time; with no main turn running, the person's
// words are taken as before.

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// personAt holds when the person's message a turn answers came (its inbox file's time), by personKey,
// until its first answer (personWaited); set by takeInbox (main turn) and laneTurn (person lane).
var personAt sync.Map

// personKey is the personAt key of the harbor in dir: its main turn, or its person lane.
func personKey(dir string, lane bool) string {
	if lane {
		return filepath.Clean(dir) + "|lane"
	}
	return filepath.Clean(dir)
}

// waitEv is the trace event of the wait from the person's (name's) words to the first answer:
// "<slug>wait", "<slug>wait.lane" for a person-lane turn (oar.Trace has no field to mark it).
func waitEv(name string, lane bool) string {
	if lane {
		return personSlug(name) + "wait.lane"
	}
	return personSlug(name) + "wait"
}

// personWaited writes the waitEv trace line (the person's word → first answer) for the turn's
// message of the person (name), once.
func personWaited(dir, name string, lane bool) {
	if at, ok := personAt.LoadAndDelete(personKey(dir, lane)); ok {
		tr, done := traceFile(dir)
		tr(oar.Trace{Ev: waitEv(name, lane), Took: max(time.Since(at.(time.Time)), 1)})
		done()
	}
}

// lanes are the person lanes open now: a harbor's inbox → its claim (func(name, text string) bool),
// asked by the main turn's watcher (lookForAdded) for each new message; true: the lane took it.
var lanes sync.Map

// laneHead begins the digest line a person-lane turn leaves in the main inbox; name is the person's name.
func laneHead(name string) string { return "[" + personSlug(name) + " lane] " }

// openLane opens the person lane of the harbor in dir for its main turn; the func it gives closes it
// and waits for a lane turn still running (none outlives the main turn).
func (a *app) openLane(ctx context.Context, dir string, m vessel.Manifest) func() {
	inbox, la := filepath.Join(dir, "run", "inbox"), *a // a copy: cause, thread, empty stay the main turn's
	idRe, slug := personIDRe(m.PersonName()), personSlug(m.PersonName())
	var mu sync.Mutex
	var closed bool
	var busy atomic.Bool
	var wg sync.WaitGroup
	lanes.Store(inbox, func(name, text string) bool {
		mu.Lock()
		defer mu.Unlock()
		if loc := idRe.FindStringIndex(text); closed || loc == nil || loc[0] != 0 || !busy.CompareAndSwap(false, true) {
			return false // not the person's words alone, or a lane turn runs: the main turn takes it
		}
		src, f := filepath.Join(inbox, name), filepath.Join(dir, "run", slug, name) // out of the inbox: takeInbox and the main watcher never see it
		_ = os.MkdirAll(filepath.Dir(f), 0o755)
		err := os.Rename(src, f)
		for i := 0; err != nil && i < 4; i++ { // Windows: a scanner may hold a new file a moment
			time.Sleep(20 * time.Millisecond)
			err = os.Rename(src, f)
		}
		if err != nil {
			busy.Store(false)
			return false
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer busy.Store(false)
			la.laneTurn(ctx, dir, m, f)
		}()
		return true
	})
	return func() {
		mu.Lock()
		closed = true
		mu.Unlock()
		lanes.Delete(inbox)
		wg.Wait()
	}
}

// claimed is whether the person lane of inbox took the message name with text.
func claimed(inbox, name, text string) bool {
	c, ok := lanes.Load(inbox)
	return ok && c.(func(string, string) bool)(name, text)
}

// laneTurn is one person-lane turn on the message in file f, on its own copy of the app; then the
// digest to the main inbox, and f goes.
func (a app) laneTurn(ctx context.Context, dir string, m vessel.Manifest, f string) {
	name := m.PersonName()
	b, _ := os.ReadFile(f)
	if fi, err := os.Stat(f); err == nil { // the rename kept its time: when the person said it
		personAt.Store(personKey(dir, true), fi.ModTime())
	}
	defer personAt.Delete(personKey(dir, true))
	text := strings.TrimSpace(string(b))
	a.lane, a.thread, a.cause = true, reIDs(personIDs(name, text)), ""
	_, off, _ := msg.ReadVoice(m.VoiceFile(dir), 0)
	final, err := a.harborOar(ctx, dir, m, a.laneNow(dir, m)+text, false) // text stays bare for ids and digest
	answer := final
	said, _, _ := msg.ReadVoice(m.VoiceFile(dir), off)
	for _, v := range said {
		if isPerson(v.To) && v.About == a.thread { // its answer to him, not the main turn's
			answer = v.Text
		}
	}
	if err != nil {
		answer = "(its turn failed: " + err.Error() + ")"
	}
	_, words, _ := strings.Cut(text, name+": ")
	_ = addInbox(filepath.Join(dir, "run", "inbox"), laneHead(name)+personRef(name)+" said: "+oneLine(words, 200)+" → answered: "+oneLine(answer, 300))
	_ = os.Remove(f)
}

// laneNow is the now-state a person-lane turn starts with, before the person's words: the harbor's live
// deckhands and its marks, which the lane's own history does not hold (else it asks again for
// what already runs).
func (a *app) laneNow(dir string, m vessel.Manifest) string {
	var b strings.Builder
	b.WriteString("now (live state at this lane turn; do not ask " + personRef(m.PersonName()) + " or a keeper to start what runs here):\nrunning deckhands: ")
	kids := a.liveKids(dir)
	for i, k := range kids {
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(k.name + " — " + cmp.Or(k.chainline, "(no chain line)"))
	}
	if len(kids) == 0 {
		b.WriteString("none")
	}
	b.WriteString("\nmarks:\n")
	if m.Marks != "" {
		ms, _ := oar.Marks(filepath.Join(dir, filepath.FromSlash(m.Marks)), time.Now())
		for _, k := range ms {
			b.WriteString("- [" + k.Kind + "] " + k.Text + "\n")
		}
	}
	return b.String() + "\n"
}
