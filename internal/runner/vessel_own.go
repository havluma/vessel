package runner

// A vessel's own turns (`vessel live <dir>` with no turn command): its inbox is one message for
// whole turn of the oar (fullTurn). vessel end: a last turn, learned lines to the parent, archived. vessel up: it lives.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

const (
	EndMark   = "end"         // in run: the vessel ends after its turn
	NameEnv   = "VESSEL_NAME" // the vessel (its folder's name), to the commands of its turn
	SeaEnv    = "VESSEL_SEA"  // the sea's folder: a vessel ending in it is archived beside it
	endPrompt = "You are ending. What would you do differently next time? At most three lines, or the word nothing."
)

// stallNudge: one follow-up turn of a child whose turn left no end, no wake, an empty inbox.
const stallNudge = "You ended your turn without finishing, a wake or an end: go on now, set a wake, end, or if you wait on someone write one line starting ⌛ waiting on <who>."

// waits is whether final's last non-empty line says a deliberate wait (⌛, "waiting on", "waits on"): no nudge.
func waits(final string) bool {
	lines := strings.Split(strings.TrimSpace(final), "\n")
	l := strings.ToLower(strings.TrimSpace(lines[len(lines)-1]))
	return strings.HasPrefix(l, "⌛") || strings.HasPrefix(l, "waiting on") || strings.HasPrefix(l, "waits on")
}

// learnedHow is what a parent is asked to do with a child's last lines.
const learnedHow = "Keep it in your memory if it helps your next child; tell your other children if it matters now; " +
	"if your memory already holds the same from another child, it is a fix to make at the source: say it as that (kind need) and drop it from your memory. Noise: let it go. " +
	"A lesson your children should always follow (a craft rule, not a tool bug: that is a need for the tool) belongs in a skill: " +
	"write the whole SKILL.md (front matter name and description, then the instructions; grow a skill in skills/ over adding one) " +
	"to staged/<skill>/SKILL.md in your folder and say it to the harbor in one line (kind need, about: skill <skill>)." +
	" If nothing changed, end with the one word quiet: nothing is passed on."

// ownTurn is one turn of the vessel in dir with its inbox. A turn that said nothing in its
// voice says its answer (made, about turn), but a quiet one; a failed turn says a need.
// It is false when the turn failed or ended with no text (the model refused: vant, 27 Nov).
func (a *app) ownTurn(ctx context.Context, dir string) bool {
	run := filepath.Join(dir, "run")
	text := takeInbox(filepath.Join(run, "inbox"))
	m, err := vessel.Read(dir)
	if text == "" || err != nil {
		return false
	}
	_, off, _ := msg.ReadVoice(m.VoiceFile(dir), 0) // where it ends now
	a.cause = cause(text)
	staged, _ := os.ReadFile(filepath.Join(run, "thread"))
	a.thread = cmp.Or(threadOf(text), strings.TrimSpace(string(staged)))
	defer func() { a.cause, a.thread = "", "" }()
	a.byPerson = personFirst(m.PersonName(), text)
	defer func() { a.byPerson = false }()
	turn, closeLane := a.fullTurn, func() {}
	if m.Kind == HarborKind {
		turn, closeLane = a.harborTurn, a.openLane(ctx, dir, m) // the person's words that come meanwhile get a turn of their own
	}
	steps := a.score(dir)
	prompt := staleFirst(text, steps) // the turn's message: the score board first, when this place has open steps (not on a bare rest ask)
	if board := scoreBoard(steps); board != "" && strings.TrimSpace(restAsk.ReplaceAllString(text, "")) != "" {
		prompt = board + "\n\n" + prompt
	}
	if m.Kind != DeckhandKind && exists(filepath.Join(run, "parent")) { // a child sees its end-of-turn rule (cf. stallNudge)
		prompt += "\n\nEnd this turn with a wake set, an end, or a last line starting ⌛ waiting on <who>."
	}
	a.acted = new(atomic.Bool)
	final, err := turn(ctx, dir, tideModel(run, text, m), prompt)
	closeLane()
	ok := err == nil && strings.TrimSpace(final) != ""
	if m.Kind == DeckhandKind {
		deckhandAfter(dir, final, err)
	}
	if m.Hears() { // its ears' marks stay with it
		final = earsMarks(run, final)
	}
	quiet := err == nil && slices.Contains([]string{"", "quiet"}, strings.ToLower(strings.Trim(final, " .\r\n")))
	said, _, _ := msg.ReadVoice(m.VoiceFile(dir), off)
	line1, _, _ := strings.Cut(strings.TrimSpace(final), "\n") // "·" then more lines is empty too ("·\n\ntalk" looped the tide ~7 s apart)
	whole := strings.TrimSpace(final)
	lastDot := strings.HasPrefix(text, tidewaterText) && !a.acted.Load() && strings.TrimSpace(whole[strings.LastIndex(whole, "\n")+1:]) == "·" // an idle beat without a tool call may end "·" after a remark
	a.empty = err == nil && (quiet || lastDot || strings.HasPrefix(strings.TrimSpace(line1), "·")) && !slices.ContainsFunc(said, func(v msg.Voice) bool { return v.Kind != msg.Words })
	if a.empty && strings.HasPrefix(text, tidewaterText) { // an empty link leaves the history (the log keeps it)
		tr, done := traceFile(dir)
		t0 := time.Now()
		_ = oar.Forget(filepath.Join(run, "conversation.jsonl"))
		tr(oar.Trace{Ev: "forget", Took: max(time.Since(t0), 1)})
		done()
	}
	switch {
	case err != nil:
		_ = vessel.Say(dir, m, msg.Need, "turn", "my turn failed: "+err.Error())
	case !quiet && m.Kind != HarborKind && !slices.ContainsFunc(said, func(v msg.Voice) bool { return v.Kind != msg.Words }): // a harbor's final text stays its words
		_ = vessel.Say(dir, m, msg.Made, a.turnAbout(""), final)
		for _, asker := range askers(text) { // an ask answered in plain text still reaches the asker (the harbor has no ears)
			_, _ = a.say(dir, asker, "tell", final)
		}
	}
	if m.Kind != DeckhandKind && !quiet && !waits(final) && text != stallNudge && stalled(run) {
		_ = addInbox(filepath.Join(run, "inbox"), stallNudge)
	}
	a.chainCheck(dir, strings.Contains(text, chainWake)) // a vessel with notes/score.md: an open step that nothing holds
	return ok
}

// askers are the vessels that sent an ask in text (an inbox's messages, once each).
func askers(text string) (who []string) {
	for _, part := range strings.Split(text, "\n\n") {
		if m, ok := msg.Parse(part); ok && m.Kind == msg.Ask && m.From != "" && !slices.Contains(who, m.From) {
			who = append(who, m.From)
		}
	}
	return who
}

// cause is why a turn on text runs: "by: <from> <kind>", "by: wake <n>", "by: job <id>", the distinct
// ones of its messages joined with ", "; "" when none (the person's words alone: their re says it).
func cause(text string) string {
	var by []string
	for _, part := range strings.Split(text, "\n\n") {
		var n int
		var c, job string
		if _, err := fmt.Sscanf(part, "[wake %d]", &n); err == nil {
			c = fmt.Sprintf("wake %d", n)
		} else if _, err := fmt.Sscanf(part, "[job %s", &job); err == nil {
			c = "job " + job
		} else if m, ok := msg.Parse(part); ok && m.From != "" {
			c = m.From + " " + string(m.Kind)
		}
		if c != "" && !slices.Contains(by, c) {
			by = append(by, c)
		}
	}
	if len(by) == 0 {
		return ""
	}
	return "by: " + strings.Join(by, ", ")
}

// turnAbout is the About of a turn's words and made line: "turn", then re (the person's ids) and the
// running ownTurn's cause, each after " · " when there.
func (a *app) turnAbout(re string) string {
	about := "turn"
	for _, s := range []string{cmp.Or(re, a.thread), a.cause} {
		if s != "" {
			about += " · " + s
		}
	}
	return about
}

// tideModel is m for the turn on text: a tidewater link alone runs on TidewaterModel; run/tidewater.full
// (removed here) makes that one link use the normal model.
func tideModel(run, text string, m vessel.Manifest) vessel.Manifest {
	if !strings.HasPrefix(text, tidewaterText) {
		return m
	}
	if os.Remove(filepath.Join(run, "tidewater.full")) == nil || m.TidewaterModel == "" {
		return m
	}
	m.Model = m.TidewaterModel
	return m
}

// stalled is whether a child (run/parent) has nothing that starts it again: no end asked, an
// empty inbox, no open wait (run/waits.json).
func stalled(run string) bool {
	return exists(filepath.Join(run, "parent")) && !exists(filepath.Join(run, EndMark)) && oldest(filepath.Join(run, "inbox")) == "" &&
		len(vessel.Waits(filepath.Dir(run))) == 0
}

// takeInbox takes every message waiting in inbox as one text, oldest first ("" none). From a
// run/inbox, the time of the first message of the person taken waits in personAt for the turn's first answer.
func takeInbox(inbox string) string {
	var texts []string
	var at time.Time
	dir := filepath.Dir(filepath.Dir(inbox))
	var idRe *regexp.Regexp
	if filepath.Base(inbox) == "inbox" {
		idRe = personIDRe(personOf(dir))
	}
	for f := oldest(inbox); f != "" && os.Rename(filepath.Join(inbox, f), filepath.Join(inbox, f+".taken")) == nil; f = oldest(inbox) {
		b, _ := os.ReadFile(filepath.Join(inbox, f+".taken"))
		if fi, err := os.Stat(filepath.Join(inbox, f+".taken")); err == nil && at.IsZero() && idRe != nil && idRe.Match(b) {
			at = fi.ModTime()
		}
		_ = os.Remove(filepath.Join(inbox, f+".taken"))
		texts = append(texts, strings.TrimSpace(string(b)))
	}
	if key := personKey(dir, false); filepath.Base(inbox) == "inbox" && !at.IsZero() {
		personAt.Store(key, at)
	} else if filepath.Base(inbox) == "inbox" && len(texts) > 0 {
		personAt.Delete(key) // a turn without the person's words answers none of them
	}
	return strings.Join(texts, "\n\n")
}

// addInbox puts a message in inbox. Its name is the time in ns, made unique: a coarse clock
// (Windows) gives two quick adds the same time, and the second overwrote the first; the next
// free number keeps them apart and still oldest first (the names sort by number, zero-padded).
func addInbox(inbox, text string) error {
	_ = os.MkdirAll(inbox, 0o755)
	for n := inboxNum(); ; n = inboxNum() {
		f := filepath.Join(inbox, fmt.Sprintf("%020d.md", n))
		if exists(f) {
			continue
		}
		tmp, err := os.OpenFile(f+".tmp", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) // taken by another add: the next
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = tmp.WriteString(text)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(f + ".tmp")
			return err
		}
		return os.Rename(f+".tmp", f)
	}
}

// inboxLast is the last number inboxNum gave in this process.
var inboxLast atomic.Int64

// inboxNum is the next inbox name number: the time in ns, but always above the last one given in
// this process, so a name is never reused here even when the clock does not tick.
func inboxNum() int64 {
	for {
		last := inboxLast.Load()
		n := max(time.Now().UnixNano(), last+1)
		if inboxLast.CompareAndSwap(last, n) {
			return n
		}
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// endCmd is `vessel end <dir>`: a vessel that lives ends after its turn (its live process
// ends it); else it ends now.
func (a *app) endCmd(ctx context.Context, args []string) error {
	dir, err := a.oneDir("end", args)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "run", EndMark), nil, 0o644); err != nil {
		return err
	}
	_ = vessel.StopTurn(filepath.Join(dir, "run", "turn")) // a deckhand's turn stops now
	release, err := holdLive(filepath.Join(dir, "run", LiveLock))
	if err != nil {
		fmt.Fprintf(a.out, "%s ends when its turn is over\n", filepath.Base(dir))
		return nil
	}
	defer release()
	return a.end(ctx, dir)
}

// end ends the vessel in dir: what waits for it goes, one last turn, its learned lines to its
// parent, then its folder goes to the archive beside the sea (only a vessel of $VESSEL_SEA); a
// deckhand whose report reached its parent is washed instead (its folder goes).
func (a *app) end(ctx context.Context, dir string) error {
	run, child := filepath.Join(dir, "run"), filepath.Base(dir)
	// one end only: the live loop and endCmd can both reach here (5 Dec: two "ended" in the parent)
	if f, err := os.OpenFile(filepath.Join(run, "ended"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		f.Close()
	} else if os.IsExist(err) {
		return nil
	}
	_ = os.Remove(filepath.Join(run, EndMark))
	_ = os.Remove(filepath.Join(run, "waits.json"))
	takeInbox(filepath.Join(run, "inbox"))
	m, err := vessel.Read(dir)
	var out string
	if err == nil {
		out, err = a.fullTurn(ctx, dir, m, endPrompt)
	}
	if err != nil {
		fmt.Fprintf(a.out, "%s: its last turn failed (%v); it ends without a word\n", child, err)
	}
	_ = os.Remove(filepath.Join(run, "waits.json")) // one its last turn set would fire after its end
	b, _ := os.ReadFile(filepath.Join(run, "parent"))
	parent, lines, report, told := strings.TrimSpace(string(b)), learnedLines(out), deckhandReport(run), false
	_ = os.WriteFile(filepath.Join(run, "learned.md"), []byte(lines), 0o644)
	if c := costLine(child, run); c != "" && m.Kind == DeckhandKind {
		fmt.Fprintln(a.out, c) // before it is washed: the log of the live process keeps it
	}
	if parent != "" && lines+report != "" {
		pdir, said := filepath.Join(filepath.Dir(dir), parent), ""
		err = nil // a failed last turn still tells its report
		if lines != "" {
			said = msg.Message{Kind: msg.Learned, From: child, Text: lines}.String()
		}
		if report != "" {
			full := "" // a clipped report points to the whole answer wash keeps in the parent's run/children
			if sea := a.env(SeaEnv); strings.HasSuffix(report, "…") && m.Kind == DeckhandKind && sea != "" && filepath.Clean(sea) == filepath.Dir(dir) {
				full = " (full: run/children/" + child + ".md)"
			}
			said = strings.TrimSpace("Its report: " + report + full + "\n" + said)
		}
		if m.Work != "" {
			said += "\nIt worked in " + m.Work + " (its state is not in it)."
		}
		if parent == "harbor" { // the harbor's own process lives by its window
			if pdir = a.env(HarborEnv); pdir == "" {
				err = fmt.Errorf("no harbor here ($%s)", HarborEnv)
			}
		} else if _, err = vessel.Read(pdir); err == nil {
			defer a.upFrom(dir, pdir)
		}
		if err == nil {
			thread, _ := os.ReadFile(filepath.Join(run, "thread")) // the thread its chore came in, " (re: N)"
			err = addInbox(filepath.Join(pdir, "run", "inbox"), "Your child "+child+" ended"+strings.TrimSuffix(" ("+strings.TrimSpace(string(thread))+")", " ()")+". Its last words:\n"+said+"\n\n"+learnedHow)
			told = err == nil
		}
		if err != nil {
			fmt.Fprintf(a.out, "%s: could not tell %s what it learned: %v\n", child, parent, err)
		}
	}
	if sea := a.env(SeaEnv); sea == "" || filepath.Clean(sea) != filepath.Dir(dir) {
		fmt.Fprintf(a.out, "%s ended; its folder stays (not in $%s)\n", child, SeaEnv)
		return nil
	}
	_ = os.Remove(filepath.Join(run, LiveLock))
	if told && m.Kind == DeckhandKind { // its report is with its parent: it is washed
		return a.wash(dir)
	}
	to := filepath.Join(filepath.Dir(filepath.Dir(dir)), "archive", "vessels", child+"-"+time.Now().Format("20060102-150405"))
	if err = os.MkdirAll(filepath.Dir(to), 0o755); err == nil {
		err = os.Rename(dir, to)
	}
	if err != nil {
		return fmt.Errorf("%s ended, but its folder stays (%v)", child, err)
	}
	fmt.Fprintf(a.out, "%s ended; its folder is archived in %s\n", child, to)
	return nil
}

// learnedLines are at most three lines of the last answer ("" for the word nothing).
func learnedLines(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			keep = append(keep, l)
		}
	}
	if len(keep) == 0 || len(keep) == 1 && strings.ToLower(strings.Trim(keep[0], " *_\"'.")) == "nothing" {
		return ""
	}
	return strings.Join(keep[:min(3, len(keep))], "\n")
}

// oneDir is the one vessel folder of the command name's args.
func (a *app) oneDir(name string, args []string) (string, error) {
	fs := a.flags(name)
	if err := parse(fs, args); err != nil || fs.NArg() != 1 {
		return "", cmp.Or(err, error(usageError{"vessel " + name + " <dir>"}))
	}
	dir, _ := filepath.Abs(fs.Arg(0))
	if _, err := vessel.Read(dir); err != nil {
		return "", err
	}
	return dir, os.MkdirAll(filepath.Join(dir, "run"), 0o755)
}

// up is `vessel up <dir>`: the vessel lives (vessel live, started when run/live.lock is dead).
func (a *app) up(args []string) error {
	dir, err := a.oneDir("up", args)
	if err == nil {
		var pid int
		pid, err = a.upDir(dir)
		fmt.Fprintf(a.out, "%s lives (pid %d)\n", filepath.Base(dir), pid)
	}
	return err
}

// revive is `vessel revive <harbor-dir>`: the harbor and each folder in its sea ($VESSEL_SEA, else
// <dir>/../vessels) with a dead run/live.lock and a message waiting start again, as vessel up does
// (after a restart of the machine: they take what waits for them); the harbor starts even with an empty inbox.
func (a *app) revive(args []string) error {
	dir, err := a.oneDir("revive", args)
	if err != nil {
		return err
	}
	sea := cmp.Or(a.env(SeaEnv), filepath.Join(filepath.Dir(dir), "vessels"))
	dirs := []string{dir}
	ents, _ := os.ReadDir(sea)
	for _, e := range ents {
		if d := filepath.Join(sea, e.Name()); e.IsDir() && d != dir {
			dirs = append(dirs, d)
		}
	}
	for _, d := range dirs {
		b, err := os.ReadFile(filepath.Join(d, "run", LiveLock))
		if pid, _ := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && (pid <= 0 || !alive(pid)) && (d == dir || oldest(filepath.Join(d, "run", "inbox")) != "") {
			if d == dir {
				pid, err = a.upDir(d)
			} else { // the harbor's [[mcp]] header env stays its own
				pid, err = a.upFrom(dir, d)
			}
			fmt.Fprintf(a.out, "%s lives again (pid %d, %v)\n", filepath.Base(d), pid, err)
		}
	}
	return nil
}

// harborEnv gives a harbor (kind harbor) its own folder as $VESSEL_HARBOR and the vessels beside it as
// $VESSEL_SEA, for itself and what it starts, where they are not set (vessel up and live both).
func (a *app) harborEnv(dir string) {
	if m, err := vessel.Read(dir); err != nil || m.Kind != HarborKind {
		return
	}
	env := a.env
	set := map[string]string{HarborEnv: dir, SeaEnv: filepath.Join(filepath.Dir(dir), "vessels")}
	for k, v := range set {
		if env(k) == "" {
			a.environ = append(a.environ[:len(a.environ):len(a.environ)], k+"="+v)
		}
	}
	a.env = func(k string) string { return cmp.Or(env(k), set[k]) }
}

// upFrom is upDir(to) started from the process of the vessel in from, in environFrom(from, to).
func (a *app) upFrom(from, to string) (int, error) {
	b := *a
	b.environ = a.environFrom(from, to)
	return b.upDir(to)
}

// environFrom is a.environ for a process of the vessel in to started from the vessel in from:
// without any env var from's [[mcp]] headers name (its MCP client's only), even one to's own
// [[mcp]] names: to writes its own vessel.toml, so naming it there must not hand it from's secret.
func (a *app) environFrom(from, to string) []string {
	m, err := vessel.Read(from)
	if err != nil || a.environ == nil {
		return a.environ
	}
	return withoutMCPEnv(a.environ, m.MCP)
}

// upDir starts `vessel live <dir>` detached when it does not live; its pid. Its output goes to
// vessel-runs/<name>.log beside the sea.
func (a *app) upDir(dir string) (int, error) { return a.upDirWith(dir, liveExe) }

// upDirFrom is upDir(dir) started from the binary at exe: a live vessel restarts on the path it
// watched, not on liveExe read again (a tide moved the running file aside, and that read gives it).
func (a *app) upDirFrom(exe, dir string) (int, error) {
	return a.upDirWith(dir, func() (string, error) { return exe, nil })
}

func (a *app) upDirWith(dir string, binary func() (string, error)) (int, error) {
	b, _ := os.ReadFile(filepath.Join(dir, "run", LiveLock))
	if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && alive(pid) {
		return pid, nil
	}
	exe, err := binary()
	logf := filepath.Join(filepath.Dir(filepath.Dir(dir)), "vessel-runs", filepath.Base(dir)+".log") // never in its folder: it could not go
	if err != nil || os.MkdirAll(filepath.Dir(logf), 0o755) != nil {
		return 0, fmt.Errorf("no vessel-runs log: %v", err)
	}
	f, err := os.OpenFile(logf, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	c := exec.Command(exe, "live", dir)
	c.Dir, c.Env, c.Stdout, c.Stderr = filepath.Dir(dir), a.environ, f, f // never in its folder: it could not move
	detach(c)
	if err := c.Start(); err != nil {
		return 0, err
	}
	defer c.Process.Release() // not waited for
	return c.Process.Pid, nil
}
