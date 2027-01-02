package runner

// vessel run --turn <folder> <dir>: one turn of a vessel that carries a whole
// conversation, as a process of its own. An orchestrator that runs a long conversation
// turn by turn writes the turn's folder (vessel.Turn); the turn reads its added messages
// and its stop from there, writes its events as they come and its result at the end.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/oar/cli"
	"github.com/havluma/vessel"
)

// turnPoll is how often a turn looks at its folder for added messages and a stop.
var turnPoll = 200 * time.Millisecond

// processStart is about when this process started (a lock file says it with the pid,
// so a pid used again later is not taken for its holder).
var processStart = time.Now()

// roundContext bounds a turn by limit, the caller's ([needs] limit); <= 0: no time limit.
func roundContext(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if limit <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, limit)
}

// traceFile opens <vessel dir>/run/trace.jsonl, which lives on across turns, and returns what appends
// to it (a tool, done, compact, forget, queued, pull, mcp or the person's wait, waitEv, with Took>0; Err capped at 300 bytes) and its close.
// Write errors are ignored.
func traceFile(dir string) (func(oar.Trace), func()) {
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	tf, _ := os.OpenFile(filepath.Join(dir, "run", "trace.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if tf == nil {
		return func(oar.Trace) {}, func() {}
	}
	var mu sync.Mutex
	name := personOf(dir)
	evs := []string{"tool", "done", "compact", "forget", "queued", "pull", "mcp", waitEv(name, false), waitEv(name, true)}
	return func(tr oar.Trace) {
		if !slices.Contains(evs, tr.Ev) || tr.Took <= 0 {
			return
		}
		l, _ := json.Marshal(struct {
			At   string `json:"at"`
			Ev   string `json:"ev"`
			Tool string `json:"tool,omitempty"`
			Ms   int64  `json:"ms"`
			Err  string `json:"err,omitempty"`
		}{time.Now().Format(time.RFC3339), tr.Ev, tr.Tool, tr.Took.Milliseconds(), strings.ToValidUTF8(tr.Err[:min(len(tr.Err), 300)], "")})
		mu.Lock()
		_, _ = tf.Write(append(l, '\n'))
		mu.Unlock()
	}, func() { _ = tf.Close() }
}

func (a *app) vesselTurn(ctx context.Context, dir, folder string, own ...oar.Tool) error {
	folder, _ = filepath.Abs(folder)
	t, err := vessel.ReadTurn(folder)
	if err != nil {
		return fmt.Errorf("the turn file: %w", err)
	}
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	if m.SharedMemory && a.memoryTurn(dir) {
		defer a.memoryAfter(dir)
	}
	ctx, cancel := roundContext(ctx, t.Limit)
	defer cancel()
	result := func(r vessel.TurnResult) error {
		if err := vessel.WriteResult(folder, r); err != nil {
			return err
		}
		fmt.Fprintln(a.out, strings.TrimSpace(r.Final))
		if r.Error != "" {
			return errors.New(r.Error)
		}
		return nil
	}
	if strings.TrimSpace(t.Model) == "" { // a turn's model is its vessel.toml's ([needs] model, [provider])
		t.Model = vessel.ModelOf(m, "")
		if t.Providers == nil {
			t.Providers = m.Providers()
		}
	}
	cfg, err := a.turnConfig(dir, t)
	if err != nil {
		return result(vessel.TurnResult{Error: err.Error(), NotStarted: true})
	}
	cfg.Tools = append(cfg.Tools, own...) // the vessel's own (say, remember)
	events, err := os.OpenFile(filepath.Join(folder, vessel.EventsFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer events.Close()
	var mu sync.Mutex
	line := func(l vessel.TurnLine) {
		b, _ := json.Marshal(l)
		mu.Lock()
		_, _ = events.Write(append(b, '\n'))
		mu.Unlock()
	}
	// events.jsonl is overwritten each turn; tool and request timings also go, append-only,
	// to <vessel dir>/run/trace.jsonl, which lives on (write errors are ignored).
	keep, closeTrace := traceFile(dir)
	defer closeTrace()
	ctx = oar.WithTrace(ctx, func(tr oar.Trace) {
		b, _ := json.Marshal(tr)
		line(vessel.TurnLine{Trace: b})
		keep(tr)
	})
	sess, err := oar.Open(ctx, cfg)
	if err != nil {
		return result(vessel.TurnResult{Error: err.Error(), NotStarted: true})
	}
	var about atomic.Value
	about.Store(filepath.Base(folder))
	if t.Words != "" {
		about.Store(t.Words)
	}
	words := wordsAbout(m.VoiceFile(dir), m.Name, func() string { s, _ := about.Load().(string); return s })
	on := func(e oar.Event) {
		b, _ := json.Marshal(e)
		line(vessel.TurnLine{Event: b})
		words(e)
		noteDoing(dir, e)
		if e.Type == oar.EventToolStart {
			if a.acted != nil && !a.lane {
				a.acted.Store(true)
			}
			fmt.Fprintf(a.errOut, "· %s %s\n", e.Tool, oneLine(string(e.Args), 120))
		}
	}
	add := make(chan oar.Added)
	done := make(chan struct{})
	defer close(done)
	go watchTurn(folder, t.Inbox, add, cancel, done, heardPerson(t, m.PersonName(), &about))
	start := time.Now()
	final, err := sess.Turn(ctx, t.Prompt, add, on)
	words(oar.Event{Type: oar.EventMessageEnd}) // what is left, when it broke off
	pushMirror(dir, m, a.errOut, false)
	r := vessel.TurnResult{Final: final}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("the turn passed its time limit of %s after %s and was stopped", t.Limit, time.Since(start).Round(time.Second))
	}
	if err != nil {
		r.Error, r.Limit = err.Error(), errors.Is(err, oar.ErrLimit)
	}
	return result(r)
}

// wordsTo says the model's words in the voice at path as they come (msg.Words, from, about:
// the turn): each piece up to a line break or a sentence's end at once, the rest when its
// message ends or a tool call begins, with a line break so the words end whole.
func wordsTo(path, from, about string) func(oar.Event) {
	return wordsAbout(path, from, func() string { return about })
}

// wordsAbout is wordsTo with an About that may change while the turn runs.
func wordsAbout(path, from string, about func() string) func(oar.Event) {
	var buf string
	open := false  // a piece written that did not end its line
	wrote := false // a piece of this message written
	say := func(piece string) {
		wrote = true
		if msg.AppendWords(path, time.Now(), from, about(), piece) == nil {
			open = !strings.HasSuffix(piece, "\n")
		}
	}
	return func(e oar.Event) {
		switch e.Type {
		case oar.EventText:
			buf += e.Text
			if !wrote && quietStart(buf) {
				return // may still be only "quiet": held until the message ends
			}
			cut := strings.LastIndexByte(buf, '\n')
			for _, end := range []string{". ", "! ", "? ", ": "} {
				if i := strings.LastIndex(buf, end); i >= 0 && i+1 > cut {
					cut = i + 1
				}
			}
			if cut >= 0 {
				say(buf[:cut+1])
				buf = buf[cut+1:]
			}
		case oar.EventToolCall, oar.EventMessageEnd:
			if buf != "" || open {
				if !strings.HasSuffix(buf, "\n") {
					buf += "\n"
				}
				if wrote || !quietWords(buf) { // the words "quiet", "·" or none are not written
					say(buf)
				}
				buf = ""
			}
			wrote = false
		}
	}
}

// quietWords: the text, trimmed, is exactly the protocol word "quiet", "·" or nothing.
func quietWords(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s == "quiet" || s == "·"
}

// quietStart: the text, trimmed, could still grow into quietWords.
func quietStart(s string) bool {
	s = strings.TrimSpace(s)
	return s == "·" || strings.HasPrefix("quiet", s)
}

// waiting is a message for the running turn: its file in the inbox ("" one added in the
// turn folder) is removed once the turn took it.
type waiting struct {
	a    oar.Added
	file string
}

// takeAdded reads the messages appended to the add file since off.
func takeAdded(path string, off int64, pending []waiting) (int64, []waiting) {
	f, err := os.Open(path)
	if err != nil {
		return off, pending
	}
	defer f.Close()
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return off, pending
	}
	b, _ := io.ReadAll(f)
	i := bytes.LastIndexByte(b, '\n')
	if i < 0 {
		return off, pending
	}
	sc := bufio.NewScanner(bytes.NewReader(b[:i+1]))
	sc.Buffer(make([]byte, 1<<16), 1<<24)
	for sc.Scan() {
		var m vessel.Added
		if json.Unmarshal(sc.Bytes(), &m) == nil && strings.TrimSpace(m.Text) != "" {
			pending = append(pending, waiting{a: oar.Added{ID: m.ID, Text: m.Text}})
		}
	}
	return off + int64(i+1), pending
}

// watchTurn passes the messages added in folder ("" none) and those that come in inbox (""
// none) into the turn, and cancels it when its stop file appears, until done. A message from
// inbox is removed once the turn took it; took (nil none) hears each message the turn took.
func watchTurn(folder, inbox string, add chan<- oar.Added, stop func(), done <-chan struct{}, took ...func(oar.Added)) {
	found := make(chan []waiting)
	go lookForAdded(folder, inbox, found, stop, done, turnPoll)
	// the turn takes a message only at a step's end, in a look that does not wait: what
	// waits is offered all the time, also while the folders are read
	var pending []waiting
	for {
		var offer chan<- oar.Added
		var next oar.Added
		if len(pending) > 0 {
			offer, next = add, pending[0].a
		}
		select {
		case offer <- next:
			for _, f := range took {
				f(next)
			}
			if pending[0].file != "" {
				_ = os.Remove(pending[0].file)
			}
			pending = pending[1:]
		case w := <-found:
			pending = append(pending, w...)
		case <-done:
			return
		}
	}
}

// lookForAdded reads the messages added in folder and inbox each turnPoll, and stops the
// turn when its stop file appears, until done.
func lookForAdded(folder, inbox string, found chan<- []waiting, stop func(), done <-chan struct{}, poll time.Duration) {
	var off int64
	seen := map[string]bool{}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	for {
		var got []waiting
		if folder != "" {
			if _, err := os.Stat(filepath.Join(folder, vessel.StopFile)); err == nil {
				stop()
			}
			off, got = takeAdded(filepath.Join(folder, vessel.AddFile), off, got)
		}
		ents, _ := os.ReadDir(inbox)
		there := map[string]bool{}
		for _, e := range ents {
			there[e.Name()] = true
			if n := e.Name(); strings.HasSuffix(n, ".md") && !seen[n] {
				if b, err := os.ReadFile(filepath.Join(inbox, n)); err == nil {
					seen[n] = true
					if claimed(inbox, n, strings.TrimSpace(string(b))) { // the person's words went to a turn of their own
						continue
					}
					got = append(got, waiting{oar.Added{ID: n, Text: strings.TrimSpace(string(b))}, filepath.Join(inbox, n)})
				}
			}
		}
		// a name gone was taken: forget it, addInbox may give it to a new message
		maps.DeleteFunc(seen, func(n string, _ bool) bool { return !there[n] })
		if len(got) > 0 {
			select {
			case found <- got:
			case <-done:
				return
			}
		}
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}
}

// turnConfig is the oar's config of a turn: the settings' auth and model provider, the
// turn's folders, lines, conversation and tools.
func (a *app) turnConfig(dir string, t vessel.Turn) (oar.Config, error) {
	s, err := a.settings()
	if err != nil {
		return oar.Config{}, err
	}
	if len(t.Providers) > 0 { // the turn's own providers: its model by protocol
		s.Providers = maps.Clone(s.Providers)
		if s.Providers == nil {
			s.Providers = map[string]oar.Provider{}
		}
		maps.Copy(s.Providers, t.Providers)
	}
	work := t.Dir
	if work == "" {
		work = dir
	}
	cfg, err := a.config(cli.RunOptions{Dir: work, Tools: strings.Join(cli.RunTools, ","), Yes: true, Model: t.Model, Thinking: t.Thinking, MaxTokens: t.MaxTokens}, s)
	if err != nil {
		return cfg, err
	}
	if !t.Search {
		cfg.Only = nil // the oar's own tools, grep and glob only with Search (as a caller's Config)
	}
	cfg.Search, cfg.Thinking = t.Search, t.Thinking
	cfg.WriteDirs, cfg.ReadDirs, cfg.Protect, cfg.Allow, cfg.Look, cfg.Trusted = t.WriteDirs, t.ReadDirs, t.Protect, t.Allow, t.Look, t.Trusted
	cfg.Program = t.Program
	cfg.Secrets = append(cfg.Secrets, t.Secrets...)
	cfg.Env = append(cfg.Env, oar.WithoutKeys(t.Env)...)
	m, _ := vessel.Read(dir)
	cfg.MCP = m.MCP // [[mcp]] as vesselConfig: the header env vars only for the oar's MCP client
	cfg.Env = withoutMCPEnv(cfg.Env, m.MCP)
	cfg.Intro, cfg.Guide, cfg.Skills, cfg.ToolDirs = t.Intro, t.Guide, t.Skills, t.ToolDirs
	cfg.Checkpoint, cfg.Anchors, cfg.File = t.Checkpoint, t.Anchors, t.Conversation
	cfg.NoKeep, cfg.Marks = !t.Keep, t.Marks
	if t.Jobs != nil {
		cfg.Jobs = &oar.Jobs{Dir: t.Jobs.Dir, After: t.Jobs.After, Runner: t.Jobs.Runner}
	}
	cfg.ReadOnly, cfg.CacheTTL = t.ReadOnly, t.CacheTTL
	cfg.Tools = commandTools(t.Tools, m.Acts, work, cfg.Env)
	if m.Kind == HarborKind {
		cfg.Tools = withNewNames(cfg.Tools, a.harborActs(dir, m))
	}
	if t.Serial != nil {
		cfg.Serial = serialHold(*t.Serial)
	}
	return cfg, nil
}

// withNewNames is tools with each of more whose name it does not have yet:
// the first of a name wins (a caller's typed tool over the vessel's act of
// the same name), so the model never gets a name twice.
func withNewNames(tools, more []oar.Tool) []oar.Tool {
	for _, t := range more {
		if !slices.ContainsFunc(tools, func(o oar.Tool) bool { return o.Def.Name == t.Def.Name }) {
			tools = append(tools, t)
		}
	}
	return tools
}

// commandTools are the runner's tools: each runs its command with the call's input on
// standard input. A tool that serves an act is given only when acts (the manifest's
// [allowed] acts) has it; the rest are refused, so the model never sees them.
func commandTools(ts []vessel.TurnTool, acts []string, dir string, env []string) []oar.Tool {
	var out []oar.Tool
	for _, t := range ts {
		if t.Name == "" || len(t.Argv) == 0 || (t.Act != "" && !slices.Contains(acts, t.Act)) {
			continue
		}
		argv := t.Argv
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, oar.Tool{
			Def: oar.ToolDef{Name: t.Name, Description: t.Description, InputSchema: schema},
			Run: func(ctx context.Context, in json.RawMessage) (string, error) {
				c := exec.CommandContext(ctx, argv[0], argv[1:]...)
				c.WaitDelay = 2 * time.Second // what it started does not hold the turn once it is stopped
				c.Dir, c.Env, c.Stdin = dir, env, bytes.NewReader(in)
				var o, e bytes.Buffer
				c.Stdout, c.Stderr = &o, &e
				err := c.Run()
				res := strings.TrimSpace(o.String())
				if err != nil {
					why := strings.TrimSpace(strings.TrimSpace(res + "\n" + e.String()))
					if why == "" {
						why = err.Error()
					}
					return "", errors.New(why)
				}
				return res, nil
			},
		})
	}
	return out
}

// serialMu holds the lock within this process; the file across them.
var serialMu sync.Mutex

// serialHold is Config.Serial from a turn's lock: a call that changes something waits for
// the lock file and holds it until it is done.
func serialHold(s vessel.TurnSerial) func(tool string, input json.RawMessage) func() {
	acts, _ := regexp.Compile(s.Acts)
	if s.Acts == "" {
		acts = nil
	}
	wait := s.Wait
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	return func(tool string, input json.RawMessage) func() {
		if slices.Contains(s.Free, tool) || s.Lock == "" {
			return nil
		}
		if tool == "bash" && acts != nil {
			var in struct {
				Command string `json:"command"`
			}
			_ = json.Unmarshal(input, &in)
			if !acts.MatchString(in.Command) {
				return nil
			}
		}
		serialMu.Lock()
		end := holdLock(s.Lock, wait)
		return func() { end(); serialMu.Unlock() }
	}
}

// holdLock takes the lock file path (this process's pid and start in it), waiting at
// most long; a holder that is gone leaves it to the next.
func holdLock(path string, long time.Duration) func() {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	me := fmt.Sprintf("%d %d", os.Getpid(), processStart.UnixNano())
	for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_, _ = f.WriteString(me)
			_ = f.Close()
			return func() {
				if b, _ := os.ReadFile(path); string(b) == me {
					_ = os.Remove(path)
				}
			}
		}
		if b, err := os.ReadFile(path); err == nil {
			var pid int
			if _, err := fmt.Sscanf(string(b), "%d", &pid); err == nil && !alive(pid) {
				_ = os.Remove(path)
				continue
			}
		}
		if time.Since(start) >= long {
			return func() {}
		}
	}
}

// chainFired is the last chain wake (run/chain.fired): its line, score.md's mtime then, and when.
type chainFired struct {
	Line  string    `json:"line"`
	MTime time.Time `json:"mtime"`
	At    time.Time `json:"at"`
}

const chainWake = "chain: open step with nothing running: "

// chainHung is how long a bound chore may write nothing to its vessel-runs log before it stops holding its step.
const chainHung = 20 * time.Minute

// chainPull: how often the tick pulls the harbor's memory between turns, so an idle
// harbor sees chain steps the other place pushed.
const chainPull = 5 * time.Minute

var chainPulled time.Time

var chainTag = regexp.MustCompile(`@harbor[\w·-]*`)

// chainID is a step id "#l6" at the end of a chain line (the last one counts): what a chore's `line` names.
var chainID = regexp.MustCompile(`(?:^|\s)#([a-z0-9-]+)\b`)

// chainLineID is the id of a chain line, or "".
func chainLineID(line string) string {
	if ms := chainID.FindAllStringSubmatch(line, -1); len(ms) > 0 {
		return ms[len(ms)-1][1]
	}
	return ""
}

// scoreFile is a vessel's board of steps, in its folder; the runner only reads it.
var scoreFile = filepath.Join("notes", "score.md")

// scoreCap is the most step lines the board in a turn's message shows.
const scoreCap = 15

// stepID is line ("l6" or "#l6") as a step id (a-z, 0-9, -), "" for none.
func stepID(line string) (string, error) {
	if line = strings.TrimPrefix(strings.TrimSpace(line), "#"); line != "" && strings.Trim(line, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return "", fmt.Errorf("line %q is not a step id (a-z, 0-9, -)", line)
	}
	return line, nil
}

// dayClock is t as "08:37" on now's day, else with its day: "Mon 08:37".
func dayClock(t, now time.Time) string {
	if y, m, d := t.In(now.Location()).Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return t.In(now.Location()).Format("15:04")
	}
	return t.In(now.Location()).Format("Mon 15:04")
}

// waitWhen says when w is over, short: its time (dayClock), "when: <cmd>" or "for: <child>".
func waitWhen(w vessel.Wait, now time.Time) string {
	switch {
	case !w.Until.IsZero():
		return dayClock(w.Until, now)
	case w.Cmd != "":
		return "when: " + w.Cmd
	}
	return "for: " + w.Child
}

// scoreStep is an open step of a board that is this place's: its line, its id and what holds it:
// "⚓<kid>", "#<wait> <when>" or "⌛"; "" is an ORPHAN. stale is the whole days a ⌛ step has waited when over 48 h, else 0.
type scoreStep struct {
	line, id, holder string
	stale            int
}

// staleMark keeps since when each step of steps that only ⌛ holds has waited (run/score-since in dir, lines "<id> <RFC3339>";
// a new one starts now, one held otherwise or no longer open drops out; written only when it changes) and sets stale past 48 h.
func staleMark(dir string, steps []scoreStep, now time.Time) {
	path := filepath.Join(dir, "run", "score-since")
	old, _ := os.ReadFile(path)
	was := map[string]time.Time{}
	for _, l := range strings.Split(string(old), "\n") {
		if id, at, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if t, err := time.Parse(time.RFC3339, at); err == nil {
				was[id] = t
			}
		}
	}
	var lines []string
	for i, s := range steps {
		if s.holder != "⌛" || s.id == "" {
			continue
		}
		t := cmp.Or(was[s.id], now)
		lines = append(lines, s.id+" "+t.Format(time.RFC3339))
		if now.Sub(t) > 48*time.Hour {
			steps[i].stale = int(now.Sub(t) / (24 * time.Hour))
		}
	}
	if text := strings.Join(lines, "\n"); text != strings.TrimSpace(string(old)) {
		_ = os.WriteFile(path, []byte(text+"\n"), 0o644)
	}
}

// scoreSteps are the open steps of board (lines "- [ ] … #id"; one without an id is an ORPHAN that nothing can bind) that are place's (chainMine), each with its
// holder: a live kid whose chainline is its id, else a wait whose Line is its id, else ⌛ on the line.
// An unbound wait or kid holds nothing.
func scoreSteps(board, place string, kids []kid, ws []vessel.Wait, now time.Time) (steps []scoreStep) {
	for _, l := range strings.Split(board, "\n") {
		l = strings.TrimSpace(l)
		id := chainLineID(l)
		if !strings.HasPrefix(l, "- [ ]") || !chainMine(l, place) {
			continue
		}
		s := scoreStep{line: l, id: id}
		if i := slices.IndexFunc(kids, func(k kid) bool { return id != "" && k.chainline == id }); i >= 0 {
			s.holder = "⚓" + kids[i].name
		} else if i := slices.IndexFunc(ws, func(w vessel.Wait) bool { return id != "" && strings.TrimPrefix(w.Line, "#") == id }); i >= 0 {
			s.holder = fmt.Sprintf("#%d %s", ws[i].ID, waitWhen(ws[i], now))
		} else if strings.Contains(l, "⌛") {
			s.holder = "⌛"
		}
		steps = append(steps, s)
	}
	return steps
}

// scoreBoard is the block a turn's message starts with ("" when no step is open): "Score (n open):", then one
// line per step, its first 90 runes, " — " and its holder or ORPHAN; at most scoreCap, then "… n more".
func scoreBoard(steps []scoreStep) string {
	if len(steps) == 0 {
		return ""
	}
	lines := []string{fmt.Sprintf("Score (%d open):", len(steps))}
	for i, s := range steps {
		if i == scoreCap {
			lines = append(lines, fmt.Sprintf("… %d more", len(steps)-i))
			break
		}
		r := []rune(s.line)
		holder := cmp.Or(s.holder, "ORPHAN")
		if s.holder == "" && s.id == "" {
			holder = "ORPHAN (no id)"
		} else if s.stale > 0 {
			holder = fmt.Sprintf("⌛ STALE %dd: move or drop", s.stale)
		}
		lines = append(lines, string(r[:min(90, len(r))])+" — "+holder)
	}
	return strings.Join(lines, "\n")
}

// score is the open steps of the board of the vessel in dir (notes/score.md) with their holders; none without one.
func (a *app) score(dir string) []scoreStep {
	b, err := os.ReadFile(filepath.Join(dir, scoreFile))
	if err != nil {
		return nil
	}
	now := time.Now()
	steps := scoreSteps(string(b), filepath.Base(dir), a.liveKids(dir), vessel.Waits(dir), now)
	staleMark(dir, steps, now)
	return steps
}

// staleFirst is text, with the first STALE step to move or drop put in front of it when text is a tidewater link.
func staleFirst(text string, steps []scoreStep) string {
	if i := slices.IndexFunc(steps, func(s scoreStep) bool { return s.stale > 0 }); i >= 0 && strings.HasPrefix(text, tidewaterText) {
		return fmt.Sprintf("First: STALE #%s (⌛ %dd): move it (bind a wake or chore, or a next step) or drop the line.\n", steps[i].id, steps[i].stale) + text
	}
	return text
}

// restRefusal is why rest is refused: the first ORPHAN step of steps; "" when none.
func restRefusal(steps []scoreStep) string {
	if i := slices.IndexFunc(steps, func(s scoreStep) bool { return s.holder == "" }); i >= 0 && steps[i].id == "" {
		return "rest refused: ORPHAN (no id) " + oneLine(steps[i].line, 60) + ": give it a #id and bind a wake or chore (line), mark it ⌛, or delete the line"
	} else if i >= 0 {
		return "rest refused: ORPHAN #" + steps[i].id + ": bind a wake or chore (line), mark it ⌛, or delete the line"
	}
	return ""
}

// chainMine: a line tagged "@harbor…" is that place's step only; an untagged line is for both places.
func chainMine(line, place string) bool {
	tags := chainTag.FindAllString(line, -1)
	return len(tags) == 0 || slices.Contains(tags, "@"+place)
}

// chainClaim: a chore bound to step id may start only when score.md (just pulled) has that step open and
// it is place's (untagged or tagged @place): a done step or the other place's is refused, so two places
// never run one step.
func chainClaim(chain, id, place string) error {
	for _, l := range strings.Split(chain, "\n") {
		if l = strings.TrimSpace(l); chainLineID(l) != id || !strings.HasPrefix(l, "- [") {
			continue
		}
		if !strings.HasPrefix(l, "- [ ]") {
			return fmt.Errorf("step #%s is done in notes/score.md", id)
		}
		if !chainMine(l, place) {
			return fmt.Errorf("step #%s belongs to %s, not @%s", id, strings.Join(chainTag.FindAllString(l, -1), " "), place)
		}
		return nil
	}
	return fmt.Errorf("no step #%s in notes/score.md: write it first", id)
}

// chainDecide is the first ORPHAN step of the board's text (scoreSteps: nothing holds it) when a wake is due, else "":
// the line is not the one fired last, unless 30 minutes passed or score.md changed since and the turn just over was
// not itself a chain wake (wasWake). live are the run/chainline ids of the vessel's live children; a step is held
// only by a child or a wait bound to its id, or by ⌛ (waits on the captain).
func chainDecide(board, place string, mtime time.Time, live []string, ws []vessel.Wait, last chainFired, wasWake bool, now time.Time) string {
	var kids []kid
	for _, id := range live {
		kids = append(kids, kid{chainline: id})
	}
	for _, s := range scoreSteps(board, place, kids, ws, now) {
		if s.holder != "" {
			continue
		}
		if s.line == last.Line && now.Sub(last.At) < 30*time.Minute && (wasWake || mtime.Equal(last.MTime)) {
			return ""
		}
		return s.line
	}
	return ""
}

// kid is a live child of a harbor: its vessel name and its run/chainline (may be empty).
type kid struct{ name, chainline string }

// liveKids are the harbor's children on the sea that live: run/parent is the harbor, the pid in
// run/live.lock is alive, and not hung (its vessel-runs log has had a write within chainHung).
func (a *app) liveKids(dir string) []kid {
	var kids []kid
	sea := cmp.Or(a.env(SeaEnv), filepath.Join(filepath.Dir(dir), "vessels"))
	ents, _ := os.ReadDir(sea)
	for _, e := range ents {
		pb, _ := os.ReadFile(filepath.Join(sea, e.Name(), "run", "parent"))
		lb, _ := os.ReadFile(filepath.Join(sea, e.Name(), "run", LiveLock))
		pid, _ := strconv.Atoi(strings.TrimSpace(string(lb)))
		// hung: a live child whose vessel-runs log has had no write for chainHung no longer holds its step
		lst, lerr := os.Stat(filepath.Join(filepath.Dir(sea), "vessel-runs", e.Name()+".log"))
		hung := lerr == nil && time.Since(lst.ModTime()) > chainHung
		if par := strings.TrimSpace(string(pb)); (par == "harbor" || par == filepath.Base(dir)) && pid > 0 && alive(pid) && !hung {
			cb, _ := os.ReadFile(filepath.Join(sea, e.Name(), "run", "chainline"))
			kids = append(kids, kid{e.Name(), strings.TrimSpace(string(cb))})
		}
	}
	return kids
}

// chainCheck wakes the vessel in dir (the way a wake does) when its notes/score.md has an
// open step and nothing holds it: no live child bound to it (run/chainline), no wait bound to it (Line).
// A vessel without notes/score.md is left alone. It is asked at the end of a turn and on each tick of vessel live.
func (a *app) chainCheck(dir string, wasWake bool) {
	p := filepath.Join(dir, scoreFile)
	if !exists(p) {
		return
	}
	if time.Since(chainPulled) > chainPull && oldest(filepath.Join(dir, "run", "inbox")) == "" { // at a turn's end memoryAfter has just pulled: a waiting message need not wait for another
		chainPulled = time.Now()
		a.memoryBefore(dir)
	}
	b, err := os.ReadFile(p)
	st, err2 := os.Stat(p)
	if err != nil || err2 != nil {
		return
	}
	var live []string // the chain ids of the harbor's children that live
	for _, k := range a.liveKids(dir) {
		live = append(live, k.chainline)
	}
	fired, mark := chainFired{}, filepath.Join(dir, "run", "chain.fired")
	if fb, err := os.ReadFile(mark); err == nil {
		_ = json.Unmarshal(fb, &fired)
	}
	now := time.Now()
	line := chainDecide(string(b), filepath.Base(dir), st.ModTime(), live, vessel.Waits(dir), fired, wasWake, now)
	if line == "" {
		return
	}
	fb, _ := json.Marshal(chainFired{Line: line, MTime: st.ModTime(), At: now})
	if os.WriteFile(mark, fb, 0o644) == nil {
		_ = addInbox(filepath.Join(dir, "run", "inbox"), chainWake+line) // plain, as a wake's message comes: not the person's words
	}
}
