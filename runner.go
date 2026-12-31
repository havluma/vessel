package vessel

// What a runner of a vessel gives the agent, the same in `vessel run|talk|serve` (havluma/vessel's command) and in
// any program that carries the oar as a library: the vessel's tools (run: allowed commands
// only, say, remember), its system prompt and its model.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
)

// DefaultModel is the model of a vessel whose vessel.toml names none (or "default"): the
// oar's default family, its newest model (oar.ModelAliases).
const DefaultModel = oar.DefaultFamily

// ModelName is the model the vessel.toml names ([needs] model), DefaultModel when it names
// none or "default"; an alias ("opus") stays as written.
func (m Manifest) ModelName() string {
	if mod := strings.TrimSpace(m.Model); mod != "" && mod != "default" {
		return mod
	}
	return DefaultModel
}

// ModelOf is the model a runner uses: override when given, else the manifest's (ModelName),
// with an alias ("sonnet", "anthropic:sonnet", oar.ModelAliases) made a model id.
func ModelOf(m Manifest, override string) string {
	return oar.Alias(cmp.Or(override, m.ModelName()))
}

var (
	// readVerbs only read, so they pass for every vessel whatever its [allowed] commands (readsOnly).
	readVerbs = map[string]bool{"ls": true, "cat": true, "grep": true, "head": true, "tail": true, "wc": true, "sed": true, "cut": true, "awk": true, "date": true, "pwd": true}
	sedPrint  = regexp.MustCompile(`^(\d+(,\d+)?|/[^/]*/)p$`)
)

// ReadVerbs names the verbs that always pass (for hints).
const ReadVerbs = "ls, cat, grep, head, tail, wc, sed -n, cut, awk, date, pwd"

// readsOnly reports whether one part of a command (no pipe, redirection or substitution in it)
// only reads: a read verb with no flag that writes (sed/awk -i or -f, -delete, --in-place,
// date -s), sed only with -n and a print (1,5p, /re/p), awk without system().
func readsOnly(part string) bool {
	f := strings.Fields(part)
	if len(f) == 0 || !readVerbs[f[0]] || strings.Contains(part, "system") {
		return false
	}
	n, script := false, ""
	for _, a := range f[1:] {
		a = strings.Trim(a, `'"`)
		switch short := strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--"); {
		case a == "-n":
			n = true
		case (f[0] == "sed" || f[0] == "awk") && short && strings.ContainsAny(a, "if"), strings.HasPrefix(a, "--in-place"),
			a == "-delete", f[0] == "date" && (a == "-s" || strings.HasPrefix(a, "--set")):
			return false
		case script == "" && !strings.HasPrefix(a, "-"):
			script = a
		}
	}
	return f[0] != "sed" || n && sedPrint.MatchString(script)
}

// CommandAllowed says why a command may not run ("" when it may): every part of it (split
// at | ; & outside quotes: shellParts) must match an allowed pattern (* matches anything), and no redirection,
// substitution or line break is used. Without any * in the patterns, a pattern may also
// be the whole command (one that itself has a pipe in quotes). A part that only reads
// (readsOnly: ls, cat, grep ...) passes too.
func CommandAllowed(patterns []string, command string) string {
	match := func(s string) bool {
		for _, p := range patterns {
			if regexp.MustCompile("^" + strings.ReplaceAll(regexp.QuoteMeta(p), `\*`, ".*") + "$").MatchString(s) {
				return true
			}
		}
		return false
	}
	command = strings.TrimSpace(command)
	for _, p := range patterns {
		if p == command {
			return ""
		}
	}
	parts, why := shellParts(command)
	if why != "" {
		return why
	}
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" && !match(part) && !readsOnly(part) {
			return fmt.Sprintf("refused: %q is not among the commands this vessel may run: %s (and read-only %s)", part, strings.Join(patterns, " | "), ReadVerbs)
		}
	}
	return ""
}

// VoiceKinds are the kinds a vessel may say (the old names needs and asks too).
// state is where it stands now, in one line: a made line about StateAbout (lists show the
// last one).
var VoiceKinds = map[string]msg.Kind{"need": msg.Need, "needs": msg.Need, "ask": msg.Ask, "asks": msg.Ask, "learned": msg.Learned, "made": msg.Made, "state": msg.Made}

// StateAbout is what a vessel's state line is about: [made from x · state] <where it stands>.
const StateAbout = "state"

// WorkDir is the folder the vessel in dir works in: [vessel] work, else dir.
func (m Manifest) WorkDir(dir string) string { return cmp.Or(m.Work, dir) }

// Tools are the vessel's own tools: run (the bash of base, allowed commands only, when the
// manifest allows any), edit and write (base's, only on files matching [allowed] files'
// write in its work folder, when it allows any), say (an append to voice.log) and remember
// (replaces the memory file). said, when not nil, counts the say calls.
func Tools(dir string, m Manifest, base []oar.Tool, said *int) []oar.Tool {
	def := func(name, desc, props string) oar.ToolDef {
		return oar.ToolDef{Name: name, Description: desc, InputSchema: json.RawMessage(`{"type":"object","properties":` + props + `}`)}
	}
	var tools []oar.Tool
	for _, t := range base {
		if t.Def.Name == "bash" && len(m.Commands) > 0 {
			bash := t.Run
			t.Def.Name, t.Def.Description = "run", "Run one of the commands this vessel may run: "+strings.Join(m.Commands, " | ")+", or read-only "+ReadVerbs+" (no redirect). Anything else is refused."
			t.Run = func(ctx context.Context, in json.RawMessage) (string, error) {
				var c struct{ Command string }
				if err := json.Unmarshal(in, &c); err != nil {
					return "", err
				}
				if why := CommandAllowed(m.Commands, c.Command); why != "" {
					return "", errors.New(why)
				}
				return bash(ctx, in)
			}
			tools = append(tools, t)
		}
		if (t.Def.Name == "edit" || t.Def.Name == "write") && len(m.Write) > 0 {
			change, work := t.Run, m.WorkDir(dir)
			t.Def.Description += " Only files matching " + strings.Join(m.Write, " | ") + " in " + work + "."
			t.Run = func(ctx context.Context, in json.RawMessage) (string, error) {
				var f struct{ Path string }
				if err := json.Unmarshal(in, &f); err != nil {
					return "", err
				}
				if !Writable(work, m.Write, f.Path) {
					return "", fmt.Errorf("refused: %s is not among the files this vessel may change: %s in %s", f.Path, strings.Join(m.Write, " | "), work)
				}
				return change(ctx, in)
			}
			tools = append(tools, t)
		}
	}
	tools = append(tools, oar.Tool{
		Def: def("say", "Say something in your voice (voice.log): kind need (what you need), ask (a question for whoever listens), learned, made (what you did), or state (where you stand now, one line: lists show the last one). Optional about: a few words on what it is about.", `{"kind":{"type":"string","enum":["need","ask","learned","made","state"]},"text":{"type":"string"},"about":{"type":"string"}}`),
		Run: func(_ context.Context, in json.RawMessage) (string, error) {
			var s struct{ Kind, Text, About string }
			if err := json.Unmarshal(in, &s); err != nil {
				return "", err
			}
			kind := VoiceKinds[s.Kind]
			if s.Kind == "state" {
				s.About = StateAbout
			}
			if kind == "" || strings.TrimSpace(s.Text) == "" {
				return "", errors.New("say needs a kind (need, ask, learned, made, state) and a text")
			}
			if said != nil {
				*said++
			}
			return "said", Say(dir, m, kind, s.About, s.Text)
		}})
	if m.Memory != "" {
		path := filepath.Join(dir, filepath.FromSlash(m.Memory))
		tools = append(tools, oar.Tool{
			Def: def("remember", "Replace your memory file with this text: what you want to know next round (dated measurements, lessons). Keep it short.", `{"text":{"type":"string"}}`),
			Run: func(_ context.Context, in json.RawMessage) (string, error) {
				var r struct{ Text string }
				if err := json.Unmarshal(in, &r); err != nil || len(r.Text) > 16<<10 {
					return "", errors.New("remember needs a text of at most 16 KB")
				}
				return "remembered", os.WriteFile(path, []byte(strings.TrimSpace(r.Text)+"\n"), 0o644)
			}})
	}
	return tools
}

// Writable says whether p (relative to work, or absolute) is inside work and matches one of
// globs (relative to work: * within a folder, ** across folders).
func Writable(work string, globs []string, p string) bool {
	if !filepath.IsAbs(p) {
		p = filepath.Join(work, p)
	}
	rel, err := filepath.Rel(work, filepath.Clean(p))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	rel = filepath.ToSlash(rel)
	for _, g := range globs {
		re := regexp.QuoteMeta(strings.TrimPrefix(filepath.ToSlash(g), "./"))
		re = strings.NewReplacer(`\*\*/`, `(.*/)?`, `\*\*`, `.*`, `\*`, `[^/]*`, `\?`, `[^/]`).Replace(re)
		if regexp.MustCompile("^" + re + "$").MatchString(rel) {
			return true
		}
	}
	return false
}

// SayTo gives the say tool of tools a recipient: with to (a vessel's name, or whoever send
// knows), the text goes to it through send (vessel say), not to the voice. A say
// tool is an act, so its text is never a shell command's argument.
func SayTo(tools []oar.Tool, send func(ctx context.Context, to, kind, text string) (string, error)) []oar.Tool {
	for i, t := range tools {
		if t.Def.Name != "say" {
			continue
		}
		voice := t.Run
		t.Def.Description += " With to (a vessel's name), the text goes to that vessel as a message instead (kind: ask, tell, ripple, done or unsure; tell when none)."
		t.Def.InputSchema = json.RawMessage(strings.Replace(string(t.Def.InputSchema), `"about":`, `"to":{"type":"string"},"about":`, 1))
		t.Run = func(ctx context.Context, in json.RawMessage) (string, error) {
			var s struct{ To, Kind, Text string }
			if err := json.Unmarshal(in, &s); err != nil {
				return "", err
			}
			if strings.TrimSpace(s.To) == "" {
				return voice(ctx, in)
			}
			if strings.TrimSpace(s.Text) == "" {
				return "", errors.New("say to a vessel needs a text")
			}
			return send(ctx, strings.TrimSpace(s.To), s.Kind, strings.TrimSpace(s.Text))
		}
		tools[i] = t
	}
	return tools
}

// Intro is the system prompt: who the vessel is, its purpose, its own words ([content] self,
// else PURPOSE.md), its memory, its last words. What holds for one vessel only (what it
// keeps, how it judges) is in its own words, not here.
func Intro(dir string, m Manifest) string { return intro(dir, m, false) }

// StableIntro is Intro for a kept conversation, the same from turn to turn so its prompt cache holds:
// the date but not the minute, and no last words (the conversation holds them).
func StableIntro(dir string, m Manifest) string { return intro(dir, m, true) }

func intro(dir string, m Manifest, stable bool) string {
	cmds := "You run no commands."
	if len(m.Commands) > 0 {
		cmds = "Your commands (tool run) are limited to: " + strings.Join(m.Commands, " | ") + "."
	}
	hands := "Your tools only look: you never change or delete anything yourself."
	if len(m.Write) > 0 {
		hands = "You change files only with edit and write, and only these in " + m.WorkDir(dir) + ": " + strings.Join(m.Write, " | ") + "." +
			" Scratch and temp files go inside " + m.WorkDir(dir) + ", never /tmp or %TEMP% (refused)."
	}
	return introWith(dir, m, hands+" "+cmds, stable)
}

// IntroWith is Intro with hands, what its tools may do, said in its own words.
func IntroWith(dir string, m Manifest, hands string) string { return introWith(dir, m, hands, false) }

func introWith(dir string, m Manifest, hands string, stable bool) string {
	file := func(name string, max int) string {
		b, _ := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		s := strings.TrimSpace(string(b))
		if len(s) > max {
			s = "…" + s[len(s)-max:]
		}
		return s
	}
	where := dir
	if m.Work != "" {
		where += ", working in " + m.Work
	}
	when, last := time.Now().Format("Monday 2006-01-02 15:04 MST"), "Your last words (voice.log):\n"+file(cmp.Or(m.Voice, "voice.log"), 3000)+"\n\n"
	if stable {
		when, last = time.Now().Format("Monday 2006-01-02"), ""
	}
	return fmt.Sprintf("You are %s, a vessel: a small worker with one purpose, living in the folder %s. It is %s.\n\nPurpose: %s\n\n%s\n\n"+
		"Your memory (memory file):\n%s\n\n%s"+
		"%s "+
		"Use say for what you need, ask, learned, made or your state, one plain line each; use remember to keep what you want to know next time. Never write secrets.",
		m.Name, where, when, m.Purpose, file(cmp.Or(m.Self, "PURPOSE.md"), 6000), file(m.Memory, 8000), last, hands)
}

// Providers are the providers a vessel brings for its own model ([provider], [needs] url),
// for the runner to add where its settings do not name them: a vessel on a local model
// (Ollama, no key) needs no setup of its own. nil: none.
func (m Manifest) Providers() map[string]oar.Provider {
	name, _, ok := strings.Cut(m.Model, "/")
	p := m.Provider
	p.URL = cmp.Or(p.URL, m.URL)
	if !ok || (p.URL == "" && p.Protocol == "" && p.KeyEnv == "") {
		return nil
	}
	return map[string]oar.Provider{name: p}
}
