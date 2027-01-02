package runner

// vessel live <dir> [turn command...]: the vessel lives as a process of its own, started once.
// It holds <dir>/run/live.lock (its pid: one live process per vessel), watches <dir>/run for
// messages in run/inbox and, for each arrival, runs a turn (one at a time): its own turn
// (vessel_own.go), or the turn command, which takes the inbox, when one is given. run/live.stop
// ends it after its turn; run/end ends the vessel (vessel end). When its own binary file was
// replaced (a tide), it starts again on the new one as vessel up does once it is idle, and exits;
// run/state, the inbox and run/waits.json stay as they are. A vessel
// with ears ([listen]) hears before each look: run/hear.poke, left by a sibling that spoke, wakes it.

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// The files of a live vessel, in <dir>/run.
const (
	LiveLock = "live.lock"
	LiveStop = "live.stop"
)

// liveTick is the most a live vessel waits without looking (a missed notification).
var liveTick = time.Minute

// liveTideCap is the longest gap idle backoff gives between tidewater links (15 min: idle beats were 73% of turns, 3 Dec).
var liveTideCap = 15 * time.Minute

// liveRestLinks and liveRestTokens: a tidewater vessel rests (compacts) before its next link after this many links since its last rest, or when its last call carried (cache read + input) more tokens.
var liveRestLinks, liveRestTokens = 25, 40000

// liveRestRetry is how long a failed rest is left alone: each try holds the loop for about a minute.
var liveRestRetry = 30 * time.Minute

// tideFile is the tidewater link in run/inbox: it sorts after real messages; one at a time.
const tideFile = "zz-tidewater.md"

// tidewaterText is the message an idle vessel with tidewater gives itself.
const tidewaterText = "No one asks right now. Use this beat to reflect, one item only. Take the first open item from notes/reflect.md if it exists. If it doesn't, pick one: look back over the last hour for a slip of yours; distil one journal entry into one memory line, or decide to forget it; check one claim you made against the log; answer one real situation from your short memory and check it against the book; one idea that would help your person. Work it through. Write the result into the book, the journal or a mark (not as talk), and tick the item off in notes/reflect.md. If nothing is open and there is nothing real to think about, answer only ·"

// tideMessage is tidewaterText, with the threads a wake already holds when there are open waits (an idle link circled them).
func tideMessage(dir string) string {
	ws := vessel.Waits(dir)
	if len(ws) == 0 {
		return tidewaterText
	}
	lines := []string{tidewaterText, "Parked by a wake (don't carry these; pick another thread):"}
	now := time.Now()
	for _, w := range ws {
		then := []rune(w.Then)
		lines = append(lines, fmt.Sprintf("#%d %s — %s", w.ID, waitWhen(w, now), string(then[:min(60, len(then))])))
	}
	return strings.Join(lines, "\n")
}

// liveExe is the binary a live vessel runs from, and vessel up starts (tests give their own).
var liveExe = os.Executable

func (a *app) live(ctx context.Context, args []string) error {
	fs := a.flags("live")
	if err := parse(fs, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return usageError{"vessel live <dir> [turn command...]"}
	}
	dir, _ := filepath.Abs(fs.Arg(0))
	a.harborEnv(dir)
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(run, "inbox"), 0o755); err != nil {
		return err
	}
	release, err := holdLive(filepath.Join(run, LiveLock))
	if err != nil {
		return err
	}
	defer func() { release() }()
	jobbed := false                                                       // a jobbed deckhand finishes on its binary: a restart would inherit the job and die with this process
	if m, err := vessel.Read(dir); err == nil && m.Kind == DeckhandKind { // a deckhand's end takes the processes it started with it (Windows job object); keepers and the harbor restart on tide, their children live on
		if err := killTreeOnExit(); err != nil {
			fmt.Fprintf(a.out, "%s job object not set, its processes may outlive it: %v\n", time.Now().Format("15:04:05"), err)
		} else {
			jobbed = true
		}
	}
	exe, _ := liveExe() // its path now: a tide moves the running file aside and puts the new one here
	born, _ := os.Stat(exe)
	wait, done, err := watchDir(run)
	if err != nil {
		return err
	}
	defer func() { done() }()
	defer a.followSiblings(ctx, dir)()          // while it lives it hears its sibling harbors
	_ = os.Remove(filepath.Join(run, LiveStop)) // an old stop is not for this life
	_ = os.Remove(filepath.Join(run, "ended"))  // nor an old end: this life can end once again
	// a snapshot of its policy as it starts, for the fence
	unfence := a.writeFence(dir)
	defer func() { unfence() }()
	fmt.Fprintf(a.out, "%s live %s (pid %d)\n", time.Now().Format("15:04:05"), dir, os.Getpid())
	turn := fs.Args()[1:]
	var ebb time.Time // when the last tidewater link failed: the next comes a minute look later, on the full model
	var nap time.Time // idle backoff: no tidewater link before it; gap doubles after each empty link, any other turn resets it
	var gap time.Duration
	var links, rests int       // tidewater links since the last rest; the compactions the conversation held then
	var restAt time.Time       // after a failed rest: no new try before it
	var tideFP, emptyFP string // [tidewater] watch: the fingerprint before the running link, and before the last link that ended empty
	for {
		if _, err := os.Stat(filepath.Join(run, LiveStop)); err == nil {
			_ = os.Remove(filepath.Join(run, LiveStop))
			fmt.Fprintf(a.out, "%s stopped\n", time.Now().Format("15:04:05"))
			return nil
		}
		if v := newBinary(exe, born); v != "" && !jobbed { // idle here: no turn runs
			release() // vessel up starts it only when its lock is dead
			release = func() {}
			unfence = func() {} // the new one's file now
			pid, err := a.upDirFrom(exe, dir)
			fmt.Fprintf(a.out, "%s restarted on new binary %s (pid %d)\n", time.Now().Format("15:04:05"), v, pid)
			return err
		}
		if _, err := os.Stat(run); err != nil { // the vessel's folder went (it ended)
			return nil
		}
		if exists(filepath.Join(run, EndMark)) { // it ends: no watch holds its folder
			done()
			done = func() {}
			return a.end(ctx, dir)
		}
		if m, err := vessel.Read(dir); err == nil && (m.Hears() || m.Kind == HarborKind) { // its ears: what its siblings (a harbor: the sea) said since
			if _, err := a.hearPass(ctx, dir); err != nil {
				fmt.Fprintf(a.out, "%s hear failed: %v\n", time.Now().Format("15:04:05"), err)
			}
		}
		due := a.fireWaits(dir, time.Now())            // what waits and is over: a message in its inbox
		if oldest(filepath.Join(run, "inbox")) == "" { // a waiting message goes first: the check may pull (seconds), and it runs again at the turn's end
			a.chainCheck(dir, false) // an open step of notes/score.md with nothing running wakes it (30-min guard inside)
		}
		if first := oldest(filepath.Join(run, "inbox")); first != "" {
			// no watch during the turn: on Windows it would hold the folder, which the turn
			// moves when the vessel ends
			done()
			done = func() {}
			fmt.Fprintf(a.out, "%s turn\n", time.Now().Format("15:04:05"))
			if fi, err := os.Stat(filepath.Join(run, "inbox", first)); err == nil { // how long it waited for its turn
				tr, closeTrace := traceFile(dir)
				tr(oar.Trace{Ev: "queued", Took: max(time.Since(fi.ModTime()), 1)})
				closeTrace()
			}
			b, _ := os.ReadFile(filepath.Join(run, "inbox", first))
			line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
			vessel.SetState(dir, "turn: "+oneLine(line, 120))
			state := vessel.State(dir)
			ok := true
			if len(turn) == 0 {
				ok = a.ownTurn(ctx, dir)
			} else {
				c := exec.CommandContext(ctx, turn[0], turn[1:]...)
				c.Env, c.Stdout, c.Stderr = a.environ, a.out, a.errOut
				if err := c.Run(); err != nil {
					ok = false
					fmt.Fprintf(a.out, "%s turn failed: %v\n", time.Now().Format("15:04:05"), err)
				}
			}
			ebb = time.Time{}
			if first == tideFile {
				links++
			}
			emptyFP = ""
			if first == tideFile && ok && a.empty { // an empty link ("·" or nothing): the next waits twice as long
				emptyFP = tideFP
				gap = min(max(2*gap, liveTick), liveTideCap)
				nap = time.Now().Add(gap)
			} else if first == tideFile && ok { // a tide link with words keeps its gap and still naps: tide links never come back to back
				nap = time.Now().Add(max(gap, liveTick))
			} else { // only a message from outside resets the gap
				gap, nap = 0, time.Time{}
			}
			if first == tideFile && !ok { // a refusal fired the next link at once, 50 in 3 min; waiting for a message left it quiet (vant, 27 Nov)
				ebb = time.Now()
				fmt.Fprintf(a.out, "%s tidewater link failed: the next in %v, on the full model\n", ebb.Format("15:04:05"), liveTick)
			}
			if _, err := os.Stat(run); err != nil { // it ended: its folder went
				return nil
			}
			if vessel.State(dir) == state { // it said nothing of where it stands
				vessel.SetState(dir, "waits")
			}
			if wait, done, err = watchDir(run); err != nil {
				return err
			}
			if exists(filepath.Join(run, vessel.HearPoke)) || exists(filepath.Join(run, EndMark)) || oldest(filepath.Join(run, "inbox")) != first || newBinary(exe, born) != "" {
				continue // look again (a stop, an end, a message or a sibling's word that came during the turn); one the turn could not take waits for a change
			}
		}
		if m, err := vessel.Read(dir); err == nil && m.Tidewater && time.Since(ebb) >= liveTick && !time.Now().Before(nap) && oldest(filepath.Join(run, "inbox")) == "" { // nothing asks: it gives itself the next link, no timer
			if tideFP = watchPrint(dir, m.TidewaterWatch); tideFP != "" && tideFP == emptyFP { // nothing it would look at changed since an empty link: no call, the gap doubles
				fmt.Fprintf(a.out, "%s tidewater: skip (inputs unchanged)\n", time.Now().Format("15:04:05"))
				gap = min(max(2*gap, liveTick), liveTideCap)
				nap = time.Now().Add(gap)
				continue
			}
			read, n := carried(filepath.Join(run, "conversation.jsonl"))
			if n != rests { // a turn rested since: the count starts over
				links, rests = 0, n
			}
			if (links >= liveRestLinks || read > liveRestTokens) && !time.Now().Before(restAt) { // its history rests before the next link, as the rest tool does
				fmt.Fprintf(a.out, "%s tidewater rest after %d links (read %dk)\n", time.Now().Format("15:04:05"), links, read/1000)
				rctx, yield := context.WithCancel(ctx)
				go yieldRest(rctx, yield, filepath.Join(run, "inbox"))
				_, err := a.harborOar(rctx, dir, m, "", true)
				yielded := rctx.Err() != nil
				yield()
				if ctx.Err() != nil { // live itself was stopped, not the rest
					return ctx.Err()
				}
				switch {
				case err != nil && yielded: // a message came: its turn first, the rest when it is idle again
					fmt.Fprintf(a.out, "%s tidewater rest gave way to a message\n", time.Now().Format("15:04:05"))
					continue
				case err != nil: // the link goes on without it
					restAt = time.Now().Add(liveRestRetry)
					fmt.Fprintf(a.out, "%s tidewater rest failed, the next try in %v: %v\n", time.Now().Format("15:04:05"), liveRestRetry, err)
				default:
					links = 0
					_, rests = carried(filepath.Join(run, "conversation.jsonl"))
				}
			}
			if !ebb.IsZero() { // after a failed link: this one runs on the full model (tideModel)
				_ = os.WriteFile(filepath.Join(run, "tidewater.full"), nil, 0o644)
			}
			f, _ := os.OpenFile(filepath.Join(run, "tidewater.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
			if f != nil {
				fmt.Fprintln(f, time.Now().Format(time.RFC3339))
				f.Close()
			}
			if os.WriteFile(filepath.Join(run, "inbox", tideFile), []byte(tideMessage(dir)), 0o644) == nil { // sorts after real messages; one at a time
				continue
			}
		}
		if next := ebb.Add(liveTick); next.After(time.Now()) && next.Before(due) { // the link after a failed one
			due = next
		}
		if nap.After(time.Now()) && nap.Before(due) { // the link after an empty one
			due = nap
		}
		if err := wait(ctx, time.Until(due)); err != nil { // one timer: the minute look, or a wait sooner
			return err
		}
	}
}

// yieldRest calls yield when a message comes in inbox, until ctx ends: a rest holds the loop for
// up to a minute, and the person's words lay there meanwhile.
func yieldRest(ctx context.Context, yield func(), inbox string) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if oldest(inbox) != "" {
				yield()
				return
			}
		}
	}
}

// watchPrint is a hash of the path, size and time of each file the globs match in dir ("" with no globs).
func watchPrint(dir string, globs []string) string {
	if len(globs) == 0 {
		return ""
	}
	h := fnv.New64a()
	for _, g := range globs {
		files, _ := filepath.Glob(filepath.Join(dir, filepath.FromSlash(g)))
		for _, f := range files {
			if fi, err := os.Stat(f); err == nil {
				fmt.Fprintf(h, "%s|%d|%d\n", f, fi.Size(), fi.ModTime().UnixNano())
			}
		}
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

// carried is the cache read + input tokens of the last call in the conversation at path (0 after a
// compaction) and how many compactions it holds.
func carried(path string) (read, rests int) {
	b, _ := os.ReadFile(path)
	for _, ln := range strings.Split(string(b), "\n") {
		var l oar.Line
		if strings.Contains(ln, `"ev":"usage"`) && json.Unmarshal([]byte(ln), &l) == nil {
			read = l.In + l.CacheRead
		} else if strings.Contains(ln, `"ev":"compaction"`) {
			read, rests = 0, rests+1
		}
	}
	return read, rests
}

// newBinary is the build of the file at exe when it is another than the one the vessel started
// from (other size or time); "" while it is the same, gone or not whole (no build info yet).
func newBinary(exe string, born os.FileInfo) string {
	fi, err := os.Stat(exe)
	if err != nil || born == nil || fi.Size() == born.Size() && fi.ModTime().Equal(born.ModTime()) {
		return ""
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil {
		return ""
	}
	v := info.Main.Version
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			v += " " + s.Value
		}
	}
	return v
}

// oldest is the oldest message (*.md, by name) waiting in inbox ("" none).
func oldest(inbox string) string {
	ents, _ := os.ReadDir(inbox)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".md") {
			return e.Name()
		}
	}
	return ""
}

// holdLive takes the live lock (its pid in it); a lock whose holder is gone is taken over.
func holdLive(lock string) (func(), error) {
	for range 2 {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprint(f, os.Getpid())
			f.Close()
			return func() { _ = os.Remove(lock) }, nil
		}
		b, _ := os.ReadFile(lock)
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && alive(pid) {
			return nil, fmt.Errorf("it lives already (pid %d, %s)", pid, lock)
		}
		_ = os.Remove(lock)
	}
	return nil, errors.New("could not take " + lock)
}
