package runner

// vessel wake <dir> --in 2m | --at 17:00 | --when-cmd "<cmd>" | --for <child> [--then <text>]: a
// wait of the vessel's (run/waits.json); vessel live fires it (fireWaits).

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

func (a *app) wakeCmd(args []string) error {
	f := a.flags("wake")
	in, at := f.String("in", "", "in how long: 2m, 2h"), f.String("at", "", "at a time: 17:00")
	w := vessel.Wait{By: cmp.Or(a.env(NameEnv), personRole)}
	f.StringVar(&w.Cmd, "when-cmd", "", "when the output of this command (one of its [allowed] commands) changes")
	f.StringVar(&w.Child, "for", "", "when this child ends")
	f.StringVar(&w.Then, "then", "", "the message it gets then")
	f.StringVar(&w.Line, "line", "", "the score step id (l6 or #l6) it holds")
	cancel := f.Int("cancel", 0, "drop the wait of this number")
	list := f.Bool("list", false, "print the waits still pending")
	pos, err := parseAnywhere(f, args)
	if err != nil || len(pos) != 1 || *in+*at+w.Cmd+w.Child == "" && *cancel == 0 && !*list {
		return cmp.Or(err, error(usageError{"vessel wake <dir> --in 2m | --at 17:00 | --when-cmd \"<cmd>\" | --for <child> [--then <text>] | --cancel <id> | --list"}))
	}
	dir, _ := filepath.Abs(pos[0])
	if *list {
		ws := vessel.Waits(dir)
		if len(ws) == 0 {
			fmt.Fprintln(a.out, "none")
		}
		for _, w := range ws {
			fmt.Fprintln(a.out, waitLine(w, 60))
		}
		return nil
	}
	m, err := vessel.Read(dir)
	if line, lerr := stepID(w.Line); err == nil {
		w.Line, err = line, lerr
	}
	if t := cmp.Or(*in, *at); err == nil && t != "" {
		w.Until, err = vessel.ParseTime(t, time.Now())
	}
	if p := ""; w.Child != "" {
		if w.Child, p = a.childDir(dir, w.Child); p == "" {
			err = cmp.Or(err, fmt.Errorf("no child %s beside %s", w.Child, dir))
		}
	}
	if why := vessel.CommandAllowed(m.Commands, w.Cmd); err == nil && w.Cmd != "" && why != "" {
		err = fmt.Errorf("%s", why)
	}
	switch {
	case err != nil:
		return err
	case *cancel > 0:
		return vessel.ChangeWaits(dir, func(ws []vessel.Wait) []vessel.Wait {
			return slices.DeleteFunc(ws, func(o vessel.Wait) bool { return o.ID == *cancel })
		})
	}
	now := ""
	if w.Cmd != "" { // its output now is the baseline; fireWaits compares against it
		c := exec.Command(shellOf(), "-c", w.Cmd)
		c.Dir, c.Env = m.WorkDir(dir), a.wakeEnv(dir)
		b, _ := c.CombinedOutput()
		out := string(b)
		w.Out, w.Last, now = &out, time.Now(), "; now: "+oneLine(out, 200)
	}
	if w, err = vessel.AddWait(dir, w); err == nil {
		fmt.Fprintf(a.out, "%s waits for %s (wait %d)%s; end your turn: the message comes as a turn\n", filepath.Base(dir), w.Words(), w.ID, now)
	}
	return err
}

// waitLine is w as wake --list prints it: "<id> <cmd|at|for> <when>: <then, at most n bytes>".
func waitLine(w vessel.Wait, n int) string {
	kind, when := "for", w.Child
	if w.Cmd != "" {
		kind, when = "cmd", w.Cmd
	} else if !w.Until.IsZero() {
		kind, when = "at", w.Until.Format("Mon 15:04")
	}
	return fmt.Sprintf("%d %s %s: %s", w.ID, kind, when, oneLine(w.Then, n))
}

// wakeEnv is the env of a --when-cmd: the tools' (no model keys, no [[mcp]] header env vars),
// as its output goes back to the model.
func (a *app) wakeEnv(dir string) []string {
	env := oar.WithoutKeys(a.environ)
	if m, err := vessel.Read(dir); err == nil {
		env = withoutMCPEnv(env, m.MCP)
	}
	return env
}

// childDir finds a child by name: beside dir, as "<dir>.<name>", or in the sea ($VESSEL_SEA,
// else <dir>/../vessels); it returns the name as found and its folder ("" if nowhere).
func (a *app) childDir(dir, name string) (string, string) {
	sea := cmp.Or(a.env(SeaEnv), filepath.Join(dir, "..", "vessels"))
	for _, c := range [][2]string{{name, filepath.Join(dir, "..", name)}, {filepath.Base(dir) + "." + name, filepath.Join(dir, "..", filepath.Base(dir)+"."+name)}, {name, filepath.Join(sea, name)}} {
		if exists(c[1]) {
			return c[0], c[1]
		}
	}
	return name, ""
}

// fireWaits puts the message of each wait of dir that is over in its inbox and drops it; a
// --when-cmd runs once a minute at most. It returns when to look next (a minute, or sooner).
func (a *app) fireWaits(dir string, now time.Time) time.Time {
	outs, change, m, next := map[int]string{}, false, vessel.Manifest{}, now.Add(liveTick)
	gone := func(w vessel.Wait) bool {
		_, p := a.childDir(dir, w.Child)
		return w.Child != "" && (p == "" || !exists(filepath.Join(p, "run")) || deckhandEnded(p))
	}
	for _, w := range vessel.Waits(dir) {
		if w.Cmd != "" && now.Sub(w.Last) >= liveTick { // its first output is where it starts
			m, _ = vessel.Read(dir)
			c := exec.Command(shellOf(), "-c", w.Cmd)
			c.Dir, c.Env = m.WorkDir(dir), a.wakeEnv(dir)
			b, _ := c.CombinedOutput()
			outs[w.ID], change = string(b), true
		}
		change = change || gone(w) || !w.Until.IsZero() && !now.Before(w.Until)
		if w.Until.After(now) && w.Until.Before(next) {
			next = w.Until // one that is over for another reason wakes it once more, early
		}
	}
	var said, quiet []string
	_ = change && vessel.ChangeWaits(dir, func(ws []vessel.Wait) (keep []vessel.Wait) {
		for _, w := range ws {
			why := ""
			if out, ran := outs[w.ID]; ran {
				if w.Out != nil && *w.Out != out {
					why = "the output of `" + w.Cmd + "` changed: " + oneLine(out, 1000)
				}
				w.Out, w.Last = &out, now
			}
			if gone(w) {
				why = cmp.Or(why, "your child "+w.Child+" ended")
			} else if !w.Until.IsZero() && !now.Before(w.Until) {
				why = cmp.Or(why, "the time is up ("+w.Until.Format("Mon 15:04")+")")
			}
			if why == "" {
				keep = append(keep, w)
			} else if l := personAnswered(dir, w); l != "" {
				quiet = append(quiet, l) // the sibling answered the person: no turn
			} else {
				said = append(said, w.Message(why))
			}
		}
		return keep
	}) == nil
	var pending []string // the waits still open, so a woken vessel sees (and can cancel) stale ones
	for _, w := range vessel.Waits(dir) {
		pending = append(pending, waitLine(w, 40))
	}
	for _, s := range said {
		s += "\nYour other waits still pending (wake --cancel <number> drops one):\n" + cmp.Or(strings.Join(pending, "\n"), "none")
		_ = addInbox(filepath.Join(dir, "run", "inbox"), s)
	}
	for _, l := range quiet {
		_ = addInbox(filepath.Join(dir, "run", "quiet"), l)
	}
	if e := a.runEvery(dir, now); !e.IsZero() && e.Before(next) {
		next = e
	}
	return next
}

// everyDue: a command of [every] is due one interval after its last run.
func everyDue(last, now time.Time, every time.Duration) bool { return now.Sub(last) >= every }

// runEvery runs the [every] commands of dir that are due: no turn, no model. They run as a
// --when-cmd does (same shell, folder, environment, [allowed] check). run/every-<name>.last
// holds the last run (the first comes one interval after the start); the output is appended to
// run/every-<name>.log (a header line per run; past 200 KB the oldest half goes). A command
// that fails logs it and keeps its clock. It returns when the next is due (zero: none).
func (a *app) runEvery(dir string, now time.Time) (next time.Time) {
	m, _ := vessel.Read(dir)
	for _, e := range m.Every {
		base := filepath.Join(dir, "run", "every-"+e.Name)
		b, err := os.ReadFile(base + ".last")
		last, perr := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(b)))
		if err != nil || perr != nil { // the first look: the clock starts now
			last = now
			_ = os.WriteFile(base+".last", []byte(now.Format(time.RFC3339Nano)), 0o644)
		}
		if everyDue(last, now, e.Every) {
			last = now
			_ = os.WriteFile(base+".last", []byte(now.Format(time.RFC3339Nano)), 0o644)
			out, err := []byte(nil), error(nil)
			if why := vessel.CommandAllowed(m.Commands, e.Run); why != "" {
				err = fmt.Errorf("%s", why)
			} else {
				ctx, stop := context.WithTimeout(context.Background(), 10*time.Minute)
				c := exec.CommandContext(ctx, shellOf(), "-c", e.Run)
				c.Dir, c.Env, c.WaitDelay = m.WorkDir(dir), a.wakeEnv(dir), time.Second
				out, err = c.CombinedOutput()
				stop()
			}
			if err != nil {
				out = append(out, "error: "+err.Error()+"\n"...)
			}
			old, _ := os.ReadFile(base + ".log")
			old = append(old, ("--- " + now.Format(time.RFC3339) + " " + e.Name + ": " + e.Run + "\n")...)
			old = append(old, out...)
			if len(old) > 200_000 {
				old = old[len(old)/2:]
				if i := bytes.IndexByte(old, '\n'); i >= 0 {
					old = old[i+1:]
				}
			}
			_ = os.WriteFile(base+".log", old, 0o644)
		}
		if n := last.Add(e.Every); next.IsZero() || n.Before(next) {
			next = n
		}
	}
	return next
}

// shellOf is the shell a --when-cmd runs in: $OAR_SHELL, on Windows Git's bash (never WSL's).
func shellOf() string {
	if g, err := exec.LookPath("git"); err == nil && runtime.GOOS == "windows" && os.Getenv("OAR_SHELL") == "" {
		for _, up := range []string{"..", "../.."} { // <Git>\cmd\git.exe, <Git>\mingw64\bin\git.exe
			if b := filepath.Join(filepath.Dir(g), up, "bin", "bash.exe"); exists(b) {
				return b
			}
		}
	}
	return cmp.Or(os.Getenv("OAR_SHELL"), "bash")
}

// deckhandEnded is whether p is a deckhand that ended (no run/live.lock, its state made: or
// stuck:, as wash tests) yet still has its folder (a wash that kept unsaved work): a wait for it
// fires at its end, not at a later trim (8 Dec: five waits fired hours late, at the trim).
func deckhandEnded(p string) bool {
	if m, _ := vessel.Read(p); m.Kind != DeckhandKind || exists(filepath.Join(p, "run", LiveLock)) {
		return false
	}
	_, state, _ := strings.Cut(vessel.State(p), " ")
	return strings.HasPrefix(state, "made:") || strings.HasPrefix(state, "stuck:")
}
