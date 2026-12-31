package runner

// vessel hear <dir>: one pass of a vessel's ears ([listen] in vessel.toml). It reads the voice
// lines its siblings said since its cursor (run/listen.cursor), asks the listen model, in small
// batches of whole lines, which of them touch the vessel's purpose and why, and puts the lifted
// lines, verbatim with the why, into one message in run/inbox (one turn). Nothing lifted:
// nothing written but the cursor. Each pass is stateless; its cost goes to run/hear.log.

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

// HopMark heads a message of lifted lines: a voice line that carries it is never lifted again.
const HopMark = "[heard on the sea · hop 1]"

// hearBatch is the most lines, and hearBytes about the most bytes, the model judges at once
// (small batches: one cold pass over a long stream lifts too little). A line is never cut.
const (
	hearBatch = 12
	hearBytes = 16 << 10
)

// hearPrompt is the ears' instruction when [listen] prompt says none.
const hearPrompt = `You are the ears of one vessel. Its purpose is below. You read lines other vessels said.
LIFT a line only if it changes this vessel's work. Never lift routine status. When in doubt, skip.
Go through every line, first to last.
Answer: one line per lift, "<n> · <why, for this vessel, ≤ 15 words>", or "none".`

var liftLine = regexp.MustCompile(`(?m)^\D{0,3}(\d+)\s*[·:.)-]\s*(.+)$`)

func (a *app) hear(ctx context.Context, args []string) error {
	fs := a.flags("hear")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError{"vessel hear <dir>"}
	}
	dir, _ := filepath.Abs(fs.Arg(0))
	n, err := a.hearPass(ctx, dir)
	if err == nil {
		fmt.Fprintf(a.out, "%s lifted %d\n", time.Now().Format("15:04:05"), n)
	}
	return err
}

// hearPass is one pass of the ears of the vessel in dir: how many lines it lifted.
func (a *app) hearPass(ctx context.Context, dir string) (int, error) {
	m, err := vessel.Read(dir)
	if err != nil {
		return 0, err
	}
	voices := vessel.Voices(dir, m)
	if m.Kind == HarborKind { // the harbor's folder is beside the sea: it hears the sea; a need always
		if a.env(SeaEnv) == "" {
			return 0, nil
		}
		voices = vessel.Voices(filepath.Join(a.env(SeaEnv), m.Name), m)
	} else if !m.Hears() {
		return 0, fmt.Errorf("%s has no ears ([listen] model)", m.Name)
	}
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(run, "inbox"), 0o755); err != nil {
		return 0, err
	}
	_ = os.Remove(filepath.Join(run, vessel.HearPoke))
	if m.Hears() {
		if err := a.hearLearn(ctx, dir, m); err != nil {
			return 0, err
		}
	}
	cursor := filepath.Join(run, "listen.cursor")
	marks, ok := vessel.LoadCursor(cursor) // new ears hear from now on
	skip := m.Listen.Skip
	if skip == nil {
		skip = []string{"state", "words"}
	}
	said, err := vessel.ReadSea(voices, marks, !ok)
	if err != nil {
		return 0, err
	}
	var heard []msg.Voice
	var lifted []string
	for _, v := range said {
		switch {
		case v.From == m.Name || v.To == m.Name || strings.Contains(v.Text, HopMark):
		case m.Kind == HarborKind && v.Kind == msg.Need:
			lifted = append(lifted, msg.FormatVoice(v.Time, v.Message)+"\n  why: a need, the harbor hears every one")
		case m.Hears() && !slices.Contains(skip, string(v.Kind)) && !slices.Contains(skip, v.About):
			heard = append(heard, v)
		}
	}
	in, out, calls := 0, 0, 0
	for len(heard) > 0 {
		n, size := 0, 0
		for n < len(heard) && n < hearBatch && (n == 0 || size+len(heard[n].Text) < hearBytes) {
			size += len(heard[n].Text)
			n++
		}
		l, i, o, err := a.hearBatch(ctx, dir, m, heard[:n])
		if err != nil {
			return 0, err
		}
		lifted, in, out, calls = append(lifted, l...), in+i, out+o, calls+1
		heard = heard[n:]
	}
	if len(lifted) > 0 {
		body, tail := lifted, ""
		if m.Hears() { // numbered, for its ears' marks
			body, tail = keepLifted(run, lifted), "\n"+marksAsk+"\n"
		}
		text := HopMark + " lines other vessels said that touch your purpose (your ears lifted them; read, decide, act or not):\n\n" + strings.Join(body, "\n\n") + "\n" + tail
		if err := addInbox(filepath.Join(run, "inbox"), text); err != nil { // a unique name, written whole
			return 0, err
		}
	}
	if err := marks.Save(cursor); err != nil {
		return 0, err
	}
	if calls > 0 {
		appendLine(filepath.Join(run, "hear.log"), fmt.Sprintf("%s %s: %d calls, lifted %d, ~%d tokens in, ~%d out", time.Now().Format(time.RFC3339), m.Listen.Model, calls, len(lifted), in, out))
	}
	return len(lifted), nil
}

// hearBatch asks the listen model about the lines: the lifted ones (verbatim, with the why)
// and about how many tokens went in and out (bytes / 4).
func (a *app) hearBatch(ctx context.Context, dir string, m vessel.Manifest, lines []msg.Voice) ([]string, int, int, error) {
	purpose, _ := os.ReadFile(filepath.Join(dir, "PURPOSE.md"))
	system := cmp.Or(m.Listen.Prompt, hearPrompt) + "\n\nThe vessel: " + m.Name + ". Its purpose: " + m.Purpose + "\n" + string(purpose)
	if m.Listen.About != "" {
		system += "\nAlso: " + m.Listen.About
	}
	if l, err := os.ReadFile(filepath.Join(dir, "run", listenLearned)); err == nil {
		system += "\nLearned from the vessel's marks on earlier lifts:\n" + string(l)
	}
	var p strings.Builder
	said := make([]string, len(lines))
	for i, v := range lines {
		said[i] = msg.FormatVoice(v.Time, v.Message)
		fmt.Fprintf(&p, "%d %s\n", i+1, said[i])
	}
	answer, err := a.listenAsk(ctx, dir, m, system, p.String())
	if err != nil {
		return nil, 0, 0, err
	}
	var lifted []string
	seen := map[int]bool{}
	for _, l := range liftLine.FindAllStringSubmatch(answer, -1) {
		if n, _ := strconv.Atoi(l[1]); n >= 1 && n <= len(lines) && !seen[n] {
			seen[n] = true
			lifted = append(lifted, said[n-1]+"\n  why: "+strings.TrimSpace(l[2]))
		}
	}
	return lifted, (len(system) + p.Len()) / 4, len(answer) / 4, nil
}
