package runner

// vessel spawn <staged> <dir> [--parent p]: a staged folder (vessel.toml, PURPOSE.md, run/inbox)
// becomes the vessel dir, a child of p, and lives. A deckhand (kind = "deckhand") does one chore
// for its parent: each turn is a whole turn of the oar (as vessel run --turn, in run/turn) that
// keeps its conversation, runs the oar's guarded shell ([allowed] files: write folders, read,
// protect, secrets, trusted), with PURPOSE.md as its guide and [needs] limit and max_tokens.
// Its answer is run/answer.md (a failed turn's error run/error, "limit: " first at its limit);
// with no wait open it ends, and its end tells its parent its report line.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// DeckhandKind is the kind of a deckhand in vessel.toml.
const DeckhandKind = "deckhand"

var reportLine = regexp.MustCompile(`(?m)^[\s*_>#-]*((?:DONE|STUCK|UNSURE|QUESTION):.+)$`)

func (a *app) spawnCmd(args []string) error {
	fs := a.flags("spawn")
	parent := fs.String("parent", "", "its parent (run/parent)")
	pos, err := parseAnywhere(fs, args)
	if err != nil || len(pos) != 2 {
		return errors.Join(err, usageError{"vessel spawn <staged> <dir> [--parent p]"})
	}
	staged, _ := filepath.Abs(pos[0])
	dir, _ := filepath.Abs(pos[1])
	m, err := vessel.Read(staged)
	if err != nil {
		return err
	}
	if err := a.stampNeeds(staged, m); err != nil {
		return err
	}
	if exists(dir) {
		return fmt.Errorf("%s is there already", dir)
	}
	if err := os.MkdirAll(filepath.Join(staged, "run", "inbox"), 0o755); err != nil {
		return err
	}
	if first, _ := filepath.Glob(filepath.Join(staged, "run", "inbox", "*.md")); len(first) == 0 {
		if err := addInbox(filepath.Join(staged, "run", "inbox"), m.Purpose); err != nil { // its first turn: its purpose
			return err
		}
	}
	if *parent != "" {
		_ = os.WriteFile(filepath.Join(staged, "run", "parent"), []byte(*parent+"\n"), 0o644)
	}
	if err := os.Rename(staged, dir); err != nil {
		return err
	}
	pid, err := a.upDir(dir)
	fmt.Fprintf(a.out, "%s lives (pid %d)\n", filepath.Base(dir), pid)
	return err
}

// MaxTokensEnv is a child's token limit when its vessel.toml names none ([needs] max_tokens;
// -1: none): maren gives it to the vessels it starts, from its chore_max_tokens.
const MaxTokensEnv = "VESSEL_MAX_TOKENS"

// stampNeeds writes into a staged vessel.toml what its [needs] lacks, so the child's turns
// do not fall back to the oar's defaults unseen: max_tokens = $VESSEL_MAX_TOKENS, and its
// model (vessel.DefaultModel, the oar's default family: a turn's model is its vessel.toml's).
func (a *app) stampNeeds(staged string, m vessel.Manifest) error {
	var lines []string
	if n, err := strconv.Atoi(strings.TrimSpace(a.env(MaxTokensEnv))); m.MaxTokens == 0 && err == nil && n != 0 {
		lines = append(lines, fmt.Sprintf("max_tokens = %d", n))
	}
	if strings.TrimSpace(m.Model) == "" {
		lines = append(lines, fmt.Sprintf("model = %q", vessel.DefaultModel))
	}
	if len(lines) == 0 {
		return nil
	}
	p := filepath.Join(staged, "vessel.toml")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil // no vessel.toml of its own: nothing to stamp
	}
	line := strings.Join(lines, "\n")
	text := string(b)
	if loc := regexp.MustCompile(`(?m)^[ \t]*\[needs\][ \t]*\r?$`).FindStringIndex(text); loc != nil {
		text = text[:loc[1]] + "\n" + line + text[loc[1]:]
	} else {
		text = strings.TrimRight(text, "\r\n") + "\n\n[needs]\n" + line + "\n"
	}
	return os.WriteFile(p, []byte(text), 0o644)
}

// limitError is a turn stopped cleanly at its limit (oar.ErrLimit).
type limitError struct{ why string }

func (e limitError) Error() string        { return e.why }
func (e limitError) Is(target error) bool { return target == oar.ErrLimit }

// fullTurn is one turn of the vessel in dir with prompt, every kind alike; its answer. A
// deckhand writes in its [allowed] files write folders; any other vessel in its own folder and
// the folders its write globs name, with its intro, its say and remember tools and $VESSEL_NAME.
// run/turn.lock and run/turn.log (the prompt, then the turn) show it while it runs.
func (a *app) fullTurn(ctx context.Context, dir string, m vessel.Manifest, prompt string) (string, error) {
	run := filepath.Join(dir, "run")
	folder := filepath.Join(run, "turn")
	_ = os.RemoveAll(folder)
	work := m.WorkDir(dir)
	t := vessel.Turn{Prompt: prompt, Dir: work, WriteDirs: m.Write, ReadDirs: append(m.Read, dir), Protect: m.Protect,
		Secrets: m.Secrets, Trusted: m.Trusted, Model: vessel.ModelOf(m, ""), Providers: m.Providers(), Guide: filepath.Join(dir, "PURPOSE.md"), Keep: true,
		Conversation: filepath.Join(run, "conversation.jsonl"), MaxTokens: m.MaxTokens, Limit: time.Duration(m.Limit) * time.Second,
		Inbox: filepath.Join(run, "inbox")}
	if len(m.Trusted) > 0 {
		t.Program = m.Trusted[0]
	}
	if a.cause != "" || a.thread != "" { // why its ownTurn runs and its thread, in its words' About (else "turn", the folder's name)
		t.Words = a.turnAbout("")
	}
	if cfg, err := a.vesselConfig(dir, m, ""); err == nil {
		t.Skills = cfg.Skills
	}
	b := *a // its say tool and log are this turn's
	var own []oar.Tool
	if m.Kind != DeckhandKind {
		t.WriteDirs, t.ReadDirs = append([]string{dir}, globRoots(work, m.Write)...), append(globRoots(work, m.Read), dir)
		t.Intro, t.Guide = vessel.IntroWith(dir, m, "Your shell (bash), edit and write change files only in: "+strings.Join(t.WriteDirs, " | ")+"."+
			" Scratch and temp files go inside "+work+", never /tmp or %TEMP% (refused)."), ""
		t.Env = []string{NameEnv + "=" + filepath.Base(dir)}
		if strings.Contains(prompt, HopMark) { // lifted lines: its says would be hop 2
			t.Env = append(t.Env, HopEnv+"=1")
			b.env = func(k string) string { return cmp.Or(map[string]string{HopEnv: "1"}[k], a.env(k)) }
		}
		own = vessel.Tools(dir, m, nil, nil)
		if slices.Contains(m.Acts, "say") {
			own = vessel.SayTo(own, func(_ context.Context, to, kind, text string) (string, error) { return b.say(dir, to, kind, text) })
		}
	} else if parent := parentOf(dir); parent != "" { // its findings would die with its wash: it says them to its parent
		own = b.deckhandTools(dir, m, parent, strings.Contains(prompt, HopMark))
	}
	if err := vessel.WriteTurn(folder, t); err != nil {
		return "", err
	}
	lf, err := os.Create(filepath.Join(run, "turn.log"))
	if err != nil {
		return "", err
	}
	defer lf.Close()
	fmt.Fprintln(lf, strings.Join(strings.Fields(prompt), " ")) // whole: the console wraps it
	_ = os.WriteFile(filepath.Join(run, "turn.lock"), []byte(strconv.Itoa(os.Getpid())), 0o644)
	defer os.Remove(filepath.Join(run, "turn.lock"))
	b.out, b.errOut = io.MultiWriter(a.out, lf), io.MultiWriter(a.errOut, lf)
	_ = b.vesselTurn(ctx, dir, folder, own...)
	r, err := vessel.ReadResult(folder)
	switch {
	case err != nil:
		return "", fmt.Errorf("its turn left no result: %w", err)
	case r.Limit:
		return r.Final, limitError{r.Error}
	case r.Error != "":
		return r.Final, errors.New(r.Error)
	}
	return r.Final, nil
}

// deckhandTools are a deckhand's tools: say, and chore (a child deckhand of its own, its parent
// itself) unless its parent is a deckhand too: one level of branching. hopped: its prompt carried lifted lines.
func (a *app) deckhandTools(dir string, m vessel.Manifest, parent string, hopped bool) []oar.Tool {
	tools := []oar.Tool{deckhandSay(func(to, kind, text string) (string, error) {
		b := *a
		if to = strings.TrimSpace(to); to == "" || to == parent {
			to = parent
		} else if hopped { // a say beside its parent keeps say's hop limit, as a keeper's
			b.env = func(k string) string { return cmp.Or(map[string]string{HopEnv: "1"}[k], a.env(k)) }
		}
		return b.say(dir, to, kind, text)
	})}
	if pm, err := vessel.Read(filepath.Join(filepath.Dir(dir), parent)); err == nil && pm.Kind == DeckhandKind {
		return tools
	}
	def := oar.ToolDef{Name: "chore", Description: "Branch off: hand a chore to a deckhand of your own (name: a short word; text: the whole chore, it cannot ask; model optional, yours by default). It works on its own, in parallel with you; its report line comes to your inbox, and you do not end before it has reported. It cannot branch off again.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"},"text":{"type":"string"},"model":{"type":"string"}}}`)}
	return append(tools, oar.Tool{Def: def, Run: func(_ context.Context, raw json.RawMessage) (string, error) {
		var in struct{ Name, Text, Model string }
		b := *a
		b.out = io.Discard
		if err := json.Unmarshal(raw, &in); err != nil {
			return "", err
		} else if err := b.chore(dir, m, in.Name, in.Text, in.Model, ""); err != nil {
			return "", err
		}
		return in.Name + " works on its own; its report line comes to your inbox", nil
	}})
}

// deckhandSay is a deckhand's say tool: its text goes to send with its `to` ("": its parent) and
// kind (tell when none).
func deckhandSay(send func(to, kind, text string) (string, error)) oar.Tool {
	def := oar.ToolDef{Name: "say", Description: "Say something (kind ask, tell, ripple, done or unsure; tell when none) to your parent, who sent you (to empty), or to another vessel on the sea by its name (to; not another's deckhand; none but your own child can say back). What you found dies with you unless you say it.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"},"kind":{"type":"string","enum":["ask","tell","ripple","done","unsure"]},"text":{"type":"string"}}}`)}
	return oar.Tool{Def: def, Run: func(_ context.Context, in json.RawMessage) (string, error) {
		var s struct{ To, Kind, Text string }
		if err := json.Unmarshal(in, &s); err != nil {
			return "", err
		}
		return send(s.To, cmp.Or(s.Kind, "tell"), s.Text)
	}}
}

// globRoots are the folders of globs (relative to work): each one's part before its first wildcard.
func globRoots(work string, globs []string) []string {
	var out []string
	for _, g := range globs {
		if i := strings.IndexAny(g, "*?["); i >= 0 {
			g = filepath.Dir(g[:i] + "x")
		}
		if !filepath.IsAbs(g) {
			g = filepath.Join(work, g)
		}
		out = append(out, filepath.Clean(g))
	}
	return out
}

// deckhandAfter keeps the deckhand's answer (and error) of its turn; with no wait open it ends.
func deckhandAfter(dir, final string, err error) {
	run := filepath.Join(dir, "run")
	_ = os.WriteFile(filepath.Join(run, "answer.md"), []byte(final), 0o644)
	_ = os.Remove(filepath.Join(run, "error"))
	if err != nil {
		why := err.Error()
		if errors.Is(err, oar.ErrLimit) {
			why = "limit: " + why
		}
		_ = os.WriteFile(filepath.Join(run, "error"), []byte(why), 0o644)
	}
	if m := reportLine.FindAllStringSubmatch(final, -1); err == nil && m != nil && strings.Contains("DONESTUCK", m[len(m)-1][1][:4]) {
		// its final DONE:/STUCK: report: a wait of its own would wake it after its work is done
		dropOwnWaits(dir)
	}
	waitForKids(dir)
	if len(vessel.Waits(dir)) == 0 {
		_ = os.WriteFile(filepath.Join(run, EndMark), nil, 0o644)
	}
}

// dropOwnWaits drops dir's waits but those for a child: its work is done, they would only wake it.
func dropOwnWaits(dir string) {
	_ = vessel.ChangeWaits(dir, func(ws []vessel.Wait) []vessel.Wait {
		return slices.DeleteFunc(ws, func(w vessel.Wait) bool { return w.Child == "" })
	})
}

// waitForKids makes dir wait (as wake --for does) for each child of its own that still lives, so
// the deckhand does not end, nor wash, before the child's report line has come to its inbox.
func waitForKids(dir string) {
	sea, me := filepath.Dir(dir), filepath.Base(dir)
	es, _ := os.ReadDir(sea)
	for _, e := range es {
		kid := filepath.Join(sea, e.Name())
		if e.Name() == me || parentOf(kid) != me || !exists(filepath.Join(kid, "run")) ||
			slices.ContainsFunc(vessel.Waits(dir), func(w vessel.Wait) bool { return w.Child == e.Name() }) {
			continue
		}
		_, _ = vessel.AddWait(dir, vessel.Wait{Child: e.Name(), By: me, Then: "Its report line is in your inbox: take it into yours."})
	}
}

// costLine sums the usage events of the conversation in run: "<name> cost $0.1234 (in N out N
// cache_write N cache_read N)"; "" when it has none.
func costLine(name, run string) string {
	b, _ := os.ReadFile(filepath.Join(run, "conversation.jsonl"))
	var sum struct {
		in, out, cw, cr int
		cost            float64
	}
	found := false
	for _, l := range strings.Split(string(b), "\n") {
		var u struct {
			Ev   string  `json:"ev"`
			In   int     `json:"in"`
			Out  int     `json:"out"`
			CW   int     `json:"cache_write"`
			CR   int     `json:"cache_read"`
			Cost float64 `json:"cost"`
		}
		if !strings.Contains(l, `"ev":"usage"`) || json.Unmarshal([]byte(l), &u) != nil || u.Ev != "usage" {
			continue
		}
		found = true
		sum.in, sum.out, sum.cw, sum.cr, sum.cost = sum.in+u.In, sum.out+u.Out, sum.cw+u.CW, sum.cr+u.CR, sum.cost+u.Cost
	}
	if !found {
		return ""
	}
	return fmt.Sprintf("%s cost $%.4f (in %d out %d cache_write %d cache_read %d)", name, sum.cost, sum.in, sum.out, sum.cw, sum.cr)
}

// deckhandReport is a deckhand's report line: the last of its answer, or its error ("" none).
func deckhandReport(run string) string {
	if b, err := os.ReadFile(filepath.Join(run, "error")); err == nil {
		return "STUCK: " + oneLine(string(b), 300)
	}
	b, _ := os.ReadFile(filepath.Join(run, "answer.md"))
	if m := reportLine.FindAllStringSubmatch(string(b), -1); m != nil {
		return oneLine(m[len(m)-1][1], 300)
	}
	return oneLine(strings.TrimSpace(string(b)), 300)
}
