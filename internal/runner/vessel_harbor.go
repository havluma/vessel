package runner

// A harbor (kind "harbor") lives as `vessel live <dir>` too. Each turn takes its inbox as one
// message (the person's words are lines "<person>: ...", [vessel] person) on the oar, with its kept conversation
// (run/conversation.jsonl), its intro (purpose, self, memory, voice), its anchors and keep marks
// ([content] anchors, marks: word for word at every compaction) and its acts as tools ([allowed]
// acts: say, answer, wake, chore, rest). Only its answer act reaches the person (its final text is its
// words, inner talk), and only from the home that holds the voice (voiceBy). A rest (run/rest:
// vessel rest, the rest act) compacts its conversation after the turn.

import (
	"bytes"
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
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// HarborKind is the kind of a harbor in vessel.toml.
const HarborKind = "harbor"

// harborIntro begins a harbor's intro; name is the person's name (vessel.Manifest.PersonName).
func harborIntro(name string) string {
	ref := personRef(name)
	return "Lines in your messages that begin with \"" + name + ": \" are " + ref + "'s words. Only the answer tool reaches " + ref + ": your final text is your inner talk, " +
		"never sent to him. Keep (keep) what must survive a rest word for word. " +
		"A bash call longer than 15 s goes away as a job; its result arrives later as news. Answer what is in front of you now; never sleep, poll or loop to wait for a job.\n\n"
}

// restAsk is a line that asks for a rest ("[rest now]", "news: [maren: rest now]").
var restAsk = regexp.MustCompile(`(?m)^.*rest now\]\s*$`)

// harborTurn is one turn of the harbor in dir with prompt, then its rest when one is asked.
func (a *app) harborTurn(ctx context.Context, dir string, m vessel.Manifest, prompt string) (final string, err error) {
	rest := filepath.Join(dir, "run", "rest")
	if restAsk.MatchString(prompt) {
		_ = os.WriteFile(rest, nil, 0o644)
		prompt = strings.TrimSpace(restAsk.ReplaceAllString(prompt, ""))
	}
	if prompt != "" {
		a.thread = cmp.Or(reIDs(personIDs(m.PersonName(), prompt)), a.thread) // its says and chores carry the person's ids, else the thread it descends from
		personRe.Store(a.thread)                                              // every line to the person in this turn answers his words
		defer personRe.Store("")
		final, err = a.harborOar(ctx, dir, m, prompt+siblingWords(dir)+personFallback(dir, m, prompt, time.Now())+quietTells(dir), false) // its final text stays its words
	}
	if exists(rest) {
		_ = os.Remove(rest)
		if _, rerr := a.harborOar(ctx, dir, m, "", true); rerr != nil {
			_ = vessel.Say(dir, m, msg.Need, "rest", "my rest failed: "+rerr.Error())
		}
	}
	return final, err
}

// noAct is a tell that needs no act: its last "|" slot (without "|", its text) ends in do:-, do: - or do: none.
var noAct = regexp.MustCompile(`(?i)^(?:[^|]*|.*\|\s*)do:\s*(-|none)$`)

// deliver puts a message from a sibling in dir's run/inbox, which starts a turn; a tell that needs
// no act (noAct, or at most 3 characters) goes to run/quiet instead, shown by quietTells. An ask wakes.
func deliver(dir, from string, k msg.Kind, text string) error {
	box := "inbox"
	if t := strings.TrimSpace(text); k != msg.Ask && (utf8.RuneCountInString(t) <= 3 || noAct.MatchString(t)) {
		box = "quiet"
	}
	return addInbox(filepath.Join(dir, "run", box), msg.Message{Kind: k, From: from, Text: text}.String())
}

// quietTells are the quiet tells that came since my last turn, for the next turn ("" when none).
func quietTells(dir string) string {
	if text := takeInbox(filepath.Join(dir, "run", "quiet")); text != "" {
		return "\n\n(Quiet tells since your last turn, no act needed:\n" + text + "\n)"
	}
	return ""
}

// siblingWords is what my other homes thought since my last turn began: the words lines new in
// each run/mirror/<home>.log since its read offset (<home>.log.at; from 0 when the mirror got
// smaller), their last 4 KB, for my next turn as context ("" when none).
func siblingWords(dir string) string {
	var text string
	paths, _ := filepath.Glob(filepath.Join(dir, "run", "mirror", "*.log"))
	for _, p := range paths {
		seen, _ := os.ReadFile(p + ".at")
		b, _ := os.ReadFile(p)
		b = b[:bytes.LastIndexByte(b, '\n')+1] // whole lines: one being written is read next time
		_ = os.WriteFile(p+".at", []byte(strconv.Itoa(len(b))), 0o644)
		if n, err := strconv.Atoi(strings.TrimSpace(string(seen))); err == nil && n <= len(b) {
			b = b[n:]
		}
		head := "\n[" + strings.TrimSuffix(filepath.Base(p), ".log") + "] "
		var thought, about string // the pieces of one thought, joined: it ends at another kind of line or another turn
		flush := func() {
			if thought != "" {
				text, head = text+head+gist(thought, p), "\n"
			}
			thought = ""
		}
		for _, l := range strings.Split(string(b), "\n") {
			v, ok := msg.ParseVoice(l)
			if ok && v.Kind == msg.Words && v.About == about {
				if thought != "" && !strings.HasSuffix(thought, "\n") && !strings.HasSuffix(thought, " ") {
					thought += "\n" // pieces run together are kept apart
				}
				thought += v.Text
			} else if ok {
				flush()
				if v.Kind == msg.Words {
					about, thought = v.About, v.Text
				}
			}
		}
		flush()
	}
	if text == "" {
		return ""
	}
	text = strings.ToValidUTF8(text[max(0, len(text)-4096):], "")
	return "\n\n(Your other home's recent thinking since your last turn, context, not a message to answer:" + text + "\n)"
}

// gist is the first paragraph of a thought, cut at a sentence or line end within ~300 bytes; when
// cut (or more follows) it ends with where the whole text lies (path).
func gist(text, path string) string {
	para, _, more := strings.Cut(strings.TrimSpace(text), "\n\n")
	if len(para) > 300 {
		para, more = strings.ToValidUTF8(para[:300], ""), true
		if i := strings.LastIndexAny(para, ".!?\n"); i > 0 {
			para = para[:i+1]
		} else if i := strings.LastIndexByte(para, ' '); i > 0 {
			para = para[:i]
		}
	}
	if !more {
		return para
	}
	return strings.TrimSpace(para) + " (more: " + path + ")"
}

// personRe is "re: <id>, ..." of the person's words in the running turn ("" none): its lines to him say it.
var personRe atomic.Value

// threadRe finds a thread in an inbox text: "re: N" in a message's head line or a child's end line "(re: N)".
var threadRe = regexp.MustCompile(`(?m)(?:^\[[^\]\n]*· |\()(re: \d+)`)

// threadOf is the first thread ("re: N") in text, "" none.
func threadOf(text string) string {
	if m := threadRe.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

// toPerson says text to the person in the harbor's voice (his console follows it).
func toPerson(dir string, m vessel.Manifest, text string, lane ...string) error {
	re, _ := personRe.Load().(string)
	if len(lane) > 0 { // a person-lane turn answers its own words
		re = lane[0]
	}
	err := msg.AppendVoice(m.VoiceFile(dir), time.Now(), msg.Message{Kind: msg.Tell, From: m.Name, To: personRole, About: re, Text: strings.TrimSpace(text)})
	vessel.Poke(dir)
	if len(siblings(m)) > 0 { // a channel of the other home reads it there: at once, beside the turn (whose end pushes again, and says what failed)
		go pushMirror(dir, m, io.Discard, true)
	}
	return err
}

// harborOar runs the harbor's turn with prompt on the oar (rest: compacts its conversation).
func (a *app) harborOar(ctx context.Context, dir string, m vessel.Manifest, prompt string, rest bool) (string, error) {
	run := filepath.Join(dir, "run")
	folder, conv, inbox := filepath.Join(run, "turn"), "conversation.jsonl", filepath.Join(run, "inbox")
	if a.lane { // its own history and folder; the inbox stays the main turn's
		slug := personSlug(m.PersonName())
		folder, conv, inbox = filepath.Join(run, slug+"-turn"), slug+".jsonl", ""
	}
	_ = os.RemoveAll(folder)
	abs := absPaths
	t := vessel.Turn{Prompt: "It is " + time.Now().Format("Monday 2006-01-02 15:04 MST") + ".\n\n" + prompt, Dir: m.WorkDir(dir), WriteDirs: append([]string{dir}, abs(m.Write)...), ReadDirs: append(globRoots(m.WorkDir(dir), abs(m.Read)), filepath.Dir(dir)), // "C:/**" reads from "C:/"
		Protect: m.Protect, Secrets: m.Secrets, Trusted: m.Trusted, Model: vessel.ModelOf(m, ""), Intro: harborIntro(m.PersonName()) + vessel.StableIntro(dir, m),
		Checkpoint: true, Keep: true, Conversation: filepath.Join(run, conv), MaxTokens: m.MaxTokens, CacheTTL: "1h",
		Limit: time.Duration(m.Limit) * time.Second, Inbox: inbox}
	if exe, err := os.Executable(); err == nil { // a long bash call goes away as a job; its result comes as news (vessel job)
		t.Jobs = &vessel.TurnJobs{Dir: filepath.Join(run, "jobs"), After: 15 * time.Second, Runner: []string{exe, "job"}}
	}
	if m.Anchors != "" {
		t.Anchors = filepath.Join(dir, filepath.FromSlash(m.Anchors))
	}
	// a harbor turn: the person's words that come while it runs change its re (heardPerson); its words and its
	// answer to the person share his ids (the console puts the answer in their place); its cause says why it ran
	re, _ := personRe.Load().(string)
	if a.lane {
		re = a.thread
	}
	t.Words = a.turnAbout(re)
	if m.Marks != "" {
		t.Marks = filepath.Join(dir, filepath.FromSlash(m.Marks))
	}
	if cfg, err := a.vesselConfig(dir, m, ""); err == nil {
		t.Skills = cfg.Skills
	}
	if rest {
		cfg, err := a.turnConfig(dir, t)
		if err != nil {
			return "", err
		}
		s, err := oar.Open(ctx, cfg)
		if err != nil {
			return "", err
		}
		tr, done := traceFile(dir)
		defer done()
		if err = s.Compact(oar.WithTrace(ctx, tr)); err == nil {
			_ = vessel.Say(dir, m, msg.Made, "rest", "rested: my conversation is compacted, anchors and marks kept")
		}
		return "", err
	}
	if err := vessel.WriteTurn(folder, t); err != nil {
		return "", err
	}
	_ = a.vesselTurn(ctx, dir, folder)
	r, err := vessel.ReadResult(folder)
	switch {
	case err != nil:
		return "", fmt.Errorf("its turn left no result: %w", err)
	case r.Error != "":
		return r.Final, errors.New(r.Error)
	}
	return r.Final, nil
}

// procs are the command lines of this machine's processes (none on Windows).
var procs = "/proc/[0-9]*/cmdline"

// voiceBy is the sibling harbor that holds the voice to the person, "" when this home holds it: one
// whose live process follows this voice right now (its `vessel follow <dir> --by <name>` here) and
// beats (beating): a follow can outlive the home it was for.
func voiceBy(dir string) string {
	files, _ := filepath.Glob(procs)
	for _, f := range files {
		b, _ := os.ReadFile(f)
		args := strings.Split(string(b), "\x00")
		if i := slices.Index(args, "--by"); i > 1 && i+1 < len(args) && slices.Contains(args, "follow") && slices.ContainsFunc(args, func(s string) bool { return filepath.Clean(s) == filepath.Clean(dir) }) && beating(dir, args[i+1]) {
			return args[i+1]
		}
	}
	return ""
}

// answer says text to the person when this home holds the voice, or when the sibling that holds it left
// his words by a channel unanswered (waitedOut), else to that sibling. What a sibling has answered already
// is not answered again.
func (a *app) answer(dir string, m vessel.Manifest, text string) (string, error) {
	name := m.PersonName()
	ref := personRef(name)
	personWaited(dir, name, a.lane)
	by := voiceBy(dir)
	already := func(sib string, since time.Time) string {
		if at := answeredAt(mirrorOf(dir, sib), since); !since.IsZero() && !at.IsZero() {
			return fmt.Sprintf("NOT sent: %s already answered %s at %s (after his line at %s); if you add something new, say it as a tell to %s",
				sib, ref, at.Format("15:04:05"), since.Format("15:04:05"), sib)
		}
		return ""
	}
	if by == "" { // also where voiceBy knows nothing (Windows)
		re, _ := personRe.Load().(string)
		if a.lane {
			re = a.thread
		}
		for _, s := range siblings(m) {
			if out := already(s.name, viaAsked(dir, m, re)); out != "" {
				return out, nil
			}
		}
	} else if !waitedOut(m.VoiceFile(dir), mirrorOf(dir, by), time.Now()) {
		if out := already(by, lastPerson(m.VoiceFile(dir), time.Now())); out != "" {
			return out, nil
		}
		out, err := a.say(dir, by, "tell", forPerson(name)+text)
		return "NOT said to " + ref + ": " + by + " holds the voice, so this went to it as a tell (\"" + forPerson(name) + "...\"): " + out, err
	}
	if a.lane {
		return "said to " + ref, toPerson(dir, m, text, a.thread)
	}
	return "said to " + ref, toPerson(dir, m, text)
}

// forPerson begins a tell for the person that a home without the voice sends the sibling that holds it.
func forPerson(name string) string { return "for " + name + ": " }

// answerDesc is the answer tool's description; name is the person's name.
func answerDesc(name string) string {
	return "Answer " + personRef(name) + " from a turn of your own (news): it shows in his console as your answer."
}

// harborActs are the harbor's acts as tools, those its [allowed] acts name.
func (a *app) harborActs(dir string, m vessel.Manifest) []oar.Tool {
	tools := []oar.Tool{oar.RecallTool(dir)}
	add := func(name, desc, props string, run func(in map[string]string) (string, error)) {
		if !slices.Contains(m.Acts, name) {
			return
		}
		tools = append(tools, oar.Tool{Def: oar.ToolDef{Name: name, Description: desc, InputSchema: json.RawMessage(`{"type":"object","properties":` + props + `}`)},
			Run: func(_ context.Context, raw json.RawMessage) (string, error) {
				in := map[string]string{}
				if err := json.Unmarshal(raw, &in); err != nil {
					return "", err
				}
				return run(in)
			}})
	}
	str := `{"type":"string"}`
	quiet := func(f func(b *app) error) (string, error) { // a command of this app, its output the tool's
		b, buf := *a, &bytes.Buffer{}
		b.out = buf
		err := f(&b)
		return strings.TrimSpace(buf.String()), err
	}
	add("say", "Tell a vessel something (to: its name; kind: ask, tell, ripple, done or unsure); it answers in a turn of its own, as news for you.",
		`{"to":`+str+`,"kind":`+str+`,"text":`+str+`}`, func(in map[string]string) (string, error) {
			if isPerson(in["to"]) {
				return a.answer(dir, m, in["text"])
			}
			if strings.EqualFold(in["to"], m.Name) {
				return "", errors.New("that is you: say it to another vessel (its name)")
			}
			return a.say(dir, in["to"], in["kind"], in["text"])
		})
	add("answer", answerDesc(m.PersonName()), `{"text":`+str+`}`,
		func(in map[string]string) (string, error) { return a.answer(dir, m, in["text"]) })
	add("wake", "Wake yourself: in (2m, 2h), at (17:00), when_cmd (when its output changes), for (a deckhand: when it ends); then: the message you get; line: the #id of the score step it holds, optional. cancel: a wait's number.",
		`{"in":`+str+`,"at":`+str+`,"when_cmd":`+str+`,"for":`+str+`,"then":`+str+`,"line":`+str+`,"cancel":`+str+`}`, func(in map[string]string) (string, error) {
			args := []string{dir}
			for _, k := range []string{"in", "at", "when_cmd", "for", "then", "line", "cancel"} {
				if in[k] != "" {
					args = append(args, "--"+strings.ReplaceAll(k, "_", "-"), in[k])
				}
			}
			return quiet(func(b *app) error { return b.wakeCmd(args) })
		})
	add("chore", "Hand a long chore to a deckhand (name: a short word; text: the whole chore, it cannot ask; model optional; line: the #id of the score step it works on, optional): it works on its own and its report line comes back to you.",
		`{"name":`+str+`,"text":`+str+`,"model":`+str+`,"line":`+str+`}`, func(in map[string]string) (string, error) {
			return quiet(func(b *app) error { return b.chore(dir, m, in["name"], in["text"], in["model"], in["line"]) })
		})
	refused := false // rest is refused at most once a turn (its tools are made for each turn)
	add("rest", "Rest after this turn: your conversation is compacted; anchors and keep marks stay word for word.", `{}`,
		func(map[string]string) (string, error) {
			if why := restRefusal(a.score(dir)); why != "" && !refused {
				refused = true
				return "", errors.New(why)
			}
			return "you rest after this turn", os.WriteFile(filepath.Join(dir, "run", "rest"), nil, 0o644)
		})
	return tools
}

// chore stages a deckhand for the chore text in the sea ($VESSEL_SEA) as <name> and spawns it, the child of the harbor (of the deckhand dir, when that is one).
// line is the score step id ("l6" or "#l6") it works on: run/chainline, which chainCheck reads. The vessel never writes score.md.
func (a *app) chore(dir string, m vessel.Manifest, name, text, model, line string) error {
	sea, name, text := a.env(SeaEnv), strings.TrimSpace(name), strings.TrimSpace(text)
	parent := "harbor"
	if m.Kind == DeckhandKind { // a deckhand's chore is its own child, beside it: its report line comes to its inbox
		sea, parent = filepath.Dir(dir), filepath.Base(dir)
	}
	if sea == "" || name == "" || text == "" || strings.ContainsAny(name, `/\. `) {
		return fmt.Errorf("a chore needs a name (one word), a text and $%s", SeaEnv)
	}
	line, err := stepID(line)
	if err != nil {
		return err
	}
	if line != "" && a.memoryBefore(dir) { // claim = the pushed board: pull, then the step must be open and this place's
		if b, err := os.ReadFile(filepath.Join(dir, scoreFile)); err == nil {
			if err := chainClaim(string(b), line, filepath.Base(dir)); err != nil {
				fmt.Fprintf(a.errOut, "%s chore refused: line %s %v\n", time.Now().Format("15:04:05"), line, err)
				return err
			}
		}
	}
	staged, to := filepath.Join(dir, "run", "staged", name), filepath.Join(sea, name)
	work := filepath.ToSlash(filepath.Join(to, "work"))
	if err := os.MkdirAll(filepath.Join(staged, "work"), 0o755); err != nil {
		return err
	}
	write := fmt.Sprintf("%q", work)
	for _, w := range m.Write { // its friend paths (vant@vant:/x/**) go with its deckhand
		if isFriendPath(w) {
			write += fmt.Sprintf(", %q", w)
		}
	}
	toml := fmt.Sprintf("[vessel]\nname = %q\nkind = %q\npurpose = %q\nwork = %q\n\n[needs]\nmodel = %q\n\n[allowed]\nfiles = { write = [%s] }\n",
		name, DeckhandKind, "a deckhand's chore: "+oneLine(text, 160), work, cmp.Or(model, m.ModelName()), write)
	guide := "# A deckhand of the harbor\n\nDo exactly the chore you are given, on your own, working only in " + work +
		". End your answer with one line: DONE: <what came of it>, or STUCK: <where it stopped>, or UNSURE: <what you do not know>. Your work folder is wiped by the system when you end (not your task): before you stop, push your result or say it to your parent, or put it in that last line; a file left in the folder is lost.\n"
	if line != "" {
		if err := os.MkdirAll(filepath.Join(staged, "run"), 0o755); err != nil {
			return err
		} else if err := os.WriteFile(filepath.Join(staged, "run", "chainline"), []byte(line+"\n"), 0o644); err != nil {
			return err
		}
	}
	if err := errors.Join(os.WriteFile(filepath.Join(staged, "vessel.toml"), []byte(toml), 0o644), os.WriteFile(filepath.Join(staged, "PURPOSE.md"), []byte(guide), 0o644),
		addInbox(filepath.Join(staged, "run", "inbox"), text)); err != nil {
		return err
	}
	if a.thread != "" { // its turns and end line carry the thread
		_ = os.WriteFile(filepath.Join(staged, "run", "thread"), []byte(a.thread), 0o644)
	}
	b := *a // the deckhand's process commits with the harbor's [deckhand] git identity, if set
	b.environ = a.deckhandEnviron(filepath.Join(dir, "run"))
	return b.spawnCmd([]string{staged, to, "--parent", parent})
}

// restCmd is `vessel rest <dir>`: the harbor rests at its next turn (its live process, which
// its window starts, takes it).
func (a *app) restCmd(args []string) error {
	dir, err := a.oneDir("rest", args)
	if err == nil {
		err = addInbox(filepath.Join(dir, "run", "inbox"), "[rest now]")
	}
	return err
}
