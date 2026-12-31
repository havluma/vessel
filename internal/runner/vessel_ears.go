package runner

// The ears learn: a turn that read lifted lines ends its answer with one line, "ears: useful
// <n,..>; noise <n,..>; missed <text or ->". The runner keeps it in run/hear.marks (one JSON line,
// with the text of the lines it names) and leaves it out of what is passed on. After learnAfter
// new marks the next hear pass first asks the listen model what to lift: run/listen.learned (the
// one before in listen.learned.prev), which the hear prompt reads. vessel.toml is never written.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/oar/cli"
	"github.com/havluma/vessel"
)

const (
	hearLifted    = "hear.lifted" // the lifted lines not yet marked, by number (JSON)
	hearMarks     = "hear.marks"
	listenLearned = "listen.learned"
	learnAfter    = 10
)

// marksAsk ends a message of lifted lines.
const marksAsk = "After acting on them, end your answer with one last line: `ears: useful <n,..>; noise <n,..>; missed <short text or ->` (n: the numbers above; missed: what you should have heard and did not)."

const learnPrompt = `You teach the ears of one vessel what to lift from the lines other vessels say. Below: its purpose, what the ears learned so far, and the vessel's marks on the lines its ears lifted (useful, noise) and what they missed.
Write at most 8 short lines and nothing else: "lift more: ..." lines, "skip: ..." lines, and at most 3 "example: <a useful line, shortened>" lines.`

var earsLine, earsNums = regexp.MustCompile("(?im)^[ \t*_`>]*ears:(.*)$"), regexp.MustCompile(`(?i)(useful|noise)\W*([\d,\s]*)`)

type earsMark struct {
	Time          time.Time `json:"time"`
	Useful, Noise []string  `json:",omitempty"`
	Missed        string    `json:",omitempty"`
}

// keepLifted numbers the lifted lines after those not yet marked (run/hear.lifted).
func keepLifted(run string, lifted []string) []string {
	var all []string
	b, _ := os.ReadFile(filepath.Join(run, hearLifted))
	_ = json.Unmarshal(b, &all)
	out := make([]string, len(lifted))
	for i, l := range lifted {
		out[i] = fmt.Sprintf("%d. %s", len(all)+i+1, l)
	}
	b, _ = json.Marshal(append(all, lifted...))
	_ = os.WriteFile(filepath.Join(run, hearLifted), b, 0o644)
	return out
}

// earsMarks is a turn's answer without its ears line; the last one goes to run/hear.marks.
func earsMarks(run, final string) string {
	all := earsLine.FindAllStringSubmatch(final, -1)
	if all == nil {
		return final
	}
	body := strings.Trim(all[len(all)-1][1], " `*_")
	var lifted []string
	b, _ := os.ReadFile(filepath.Join(run, hearLifted))
	_ = json.Unmarshal(b, &lifted)
	mk := earsMark{Time: time.Now()}
	if i := strings.Index(strings.ToLower(body), "missed"); i >= 0 {
		body, mk.Missed = body[:i], strings.Trim(body[i+6:], " :;`*_")
		if mk.Missed == "-" || strings.EqualFold(mk.Missed, "none") {
			mk.Missed = ""
		}
	}
	for _, g := range earsNums.FindAllStringSubmatch(body, -1) {
		for _, f := range regexp.MustCompile(`\d+`).FindAllString(g[2], -1) {
			if n, _ := strconv.Atoi(f); n >= 1 && n <= len(lifted) {
				if strings.EqualFold(g[1], "useful") {
					mk.Useful = append(mk.Useful, lifted[n-1])
				} else {
					mk.Noise = append(mk.Noise, lifted[n-1])
				}
			}
		}
	}
	if len(mk.Useful)+len(mk.Noise) > 0 {
		_ = os.Remove(filepath.Join(run, hearLifted))
	}
	if b, _ := json.Marshal(mk); len(mk.Useful)+len(mk.Noise) > 0 || mk.Missed != "" {
		appendLine(filepath.Join(run, hearMarks), string(b))
	}
	return strings.TrimSpace(earsLine.ReplaceAllString(final, ""))
}

// hearLearn asks the listen model what to lift when learnAfter marks came since the last learn.
func (a *app) hearLearn(ctx context.Context, dir string, m vessel.Manifest) error {
	run := filepath.Join(dir, "run")
	var since time.Time
	if st, err := os.Stat(filepath.Join(run, listenLearned)); err == nil {
		since = st.ModTime()
	}
	var marks []string
	b, _ := os.ReadFile(filepath.Join(run, hearMarks))
	for _, l := range strings.Split(string(b), "\n") {
		var mk earsMark
		if json.Unmarshal([]byte(l), &mk) == nil && mk.Time.After(since) {
			marks = append(marks, l)
		}
	}
	if len(marks) < learnAfter {
		return nil
	}
	cur, _ := os.ReadFile(filepath.Join(run, listenLearned))
	purpose, _ := os.ReadFile(filepath.Join(dir, "PURPOSE.md"))
	system := learnPrompt + "\n\nThe vessel: " + m.Name + ". Its purpose: " + m.Purpose + "\n" + string(purpose)
	prompt := "Learned so far:\n" + cmp.Or(strings.TrimSpace(string(cur)), "(nothing)") + "\n\nThe marks:\n" + strings.Join(marks, "\n")
	answer, err := a.listenAsk(ctx, dir, m, system, prompt)
	if err != nil {
		return err
	}
	_ = os.Rename(filepath.Join(run, listenLearned), filepath.Join(run, listenLearned+".prev"))
	if err := os.WriteFile(filepath.Join(run, listenLearned), []byte(strings.TrimSpace(answer)+"\n"), 0o644); err != nil {
		return err
	}
	appendLine(filepath.Join(run, "hear.log"), fmt.Sprintf("%s %s learn: %d marks, ~%d tokens in, ~%d out", time.Now().Format(time.RFC3339), m.Listen.Model, len(marks), (len(system)+len(prompt))/4, len(answer)/4))
	return nil
}

// listenAsk asks the listen model once.
func (a *app) listenAsk(ctx context.Context, dir string, m vessel.Manifest, system, prompt string) (string, error) {
	s, err := a.settings()
	if err != nil {
		return "", err
	}
	cfg, err := a.config(cli.RunOptions{Dir: dir, Model: m.Listen.Model}, s)
	if err != nil {
		return "", err
	}
	return oar.Ask(ctx, cfg, system, prompt)
}

// appendLine appends a line to the file at path.
func appendLine(path, line string) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, line)
		f.Close()
	}
}
