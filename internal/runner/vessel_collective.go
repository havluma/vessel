package runner

// The collective: harbors on several machines say things to each other in the open. A harbor
// lists its siblings ([collective] siblings = ["<name> = <ssh host>:<folder>"], as = its name to
// them): a say to one goes into its inbox over ssh (vessel append), and while it lives it follows
// their voices over ssh (vessel follow), every line said to it there a message in its inbox.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

type sibling struct{ name, host, dir string }

func siblings(m vessel.Manifest) (s []sibling) {
	for _, l := range m.Siblings {
		name, at, _ := strings.Cut(l, "=")
		if host, dir, ok := strings.Cut(strings.TrimSpace(at), ":"); ok {
			s = append(s, sibling{strings.TrimSpace(name), host, dir})
		}
	}
	return s
}

// sameName: a voice line carries "·" in a name as "-".
func sameName(a, b string) bool {
	return strings.ReplaceAll(a, "·", "-") == strings.ReplaceAll(b, "·", "-")
}

// relayText is the text of a line in sibling sib's voice from from: a line another (its deckhand)
// said there keeps its sender as "[from] " before it; the sibling's own (from its name, or the name
// before "·" in it, as its voice writes it) stays as it is.
func relayText(from, sib, text string) string {
	if base, _, _ := strings.Cut(sib, "·"); from == "" || sameName(from, sib) || from == base {
		return text
	}
	return "[" + from + "] " + text
}

// myName is the harbor's name to its siblings: [collective] as, else name·host.
func myName(m vessel.Manifest) string {
	h, _ := os.Hostname()
	return cmp.Or(m.As, m.Name+"·"+strings.ToLower(h))
}

// remote runs `vessel <args>` on host over ssh (~/.local/bin is not on PATH there; tests replace it).
var remote = func(ctx context.Context, host string, args []string, in io.Reader, out io.Writer) error {
	line := "~/.local/bin/vessel"
	for _, a := range args {
		line += " '" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	tty := "-T" // a follow (no input) has a pty: on the sibling it ends when the link does
	if in == nil {
		tty = "-tt"
	}
	c := exec.CommandContext(ctx, "ssh", tty, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=30", host, line)
	c.Stdin, c.Stdout = in, out
	if in != nil {
		return c.Run()
	}
	if err := c.Start(); err != nil {
		return err
	}
	_ = endWithMe(c.Process.Pid) // without it the follow may outlive this process; its beat does not
	return c.Wait()
}

// sayRemote puts text, said by by (the harbor in dir or a deckhand of it), in sibling s's inbox and
// a line from by in the harbor's voice. There it comes from the harbor, so the answer comes back to
// it; a deckhand's has "[by] " before it, as a line relayed from a voice has (relayText).
func sayRemote(dir string, m vessel.Manifest, by string, s sibling, k msg.Kind, text, re string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	args := []string{"append", s.dir, string(k), "--from", myName(m), "--file", "-"}
	if err := remote(ctx, s.host, args, strings.NewReader(relayText(by, m.Name, text)), io.Discard); err != nil {
		return "", fmt.Errorf("%s (%s) is not reached: %w", s.name, s.host, err)
	}
	vessel.Poke(dir)
	return "delivered to " + s.name + " (a sibling harbor; don't send again): it answers in a turn of its own", msg.AppendVoice(m.VoiceFile(dir), time.Now(), msg.Message{Kind: k, From: by, To: s.name, About: re, Text: text})
}

// mirrorMu is held by the pushMirror that runs, mirrorNext by the one that waits for it.
var mirrorMu, mirrorNext sync.Mutex

// pushMirror copies my whole voice to each sibling as its run/mirror/<my name>.log (vessel
// mirror: whole, so a copy missed while it slept heals at the next turn end; its only writer).
// A sibling not reached is said once on errOut and left: no retry. My sea goes along as its
// run/mirror/sea-<my name>.json: {"written": <now>, "sea": <maren list --json>}, read "as of".
// With voiceOnly (right after an answer to the person) the sea stays for the turn's end, and when
// another push already waits this one is left: that one reads the voice when it starts.
func pushMirror(dir string, m vessel.Manifest, errOut io.Writer, voiceOnly bool) {
	if !voiceOnly {
		mirrorNext.Lock()
	} else if !mirrorNext.TryLock() {
		return
	}
	mirrorMu.Lock() // one at a time, each with the voice as it is then: an older copy never lands last
	mirrorNext.Unlock()
	defer mirrorMu.Unlock()
	b, err := os.ReadFile(m.VoiceFile(dir))
	if err != nil || len(siblings(m)) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var list []byte
	var listErr error
	if !voiceOnly {
		list, listErr = marenList(ctx)
	}
	if listErr != nil {
		fmt.Fprintf(errOut, "sea not mirrored: maren list: %v\n", listErr)
	}
	sea := fmt.Appendf(nil, `{"written":%q,"sea":%s}`+"\n", time.Now().Format(time.RFC3339), list)
	for _, s := range siblings(m) {
		if err := remote(ctx, s.host, []string{"mirror", s.dir, myName(m)}, bytes.NewReader(b), io.Discard); err != nil {
			fmt.Fprintf(errOut, "voice not mirrored to %s (%s): %v\n", s.name, s.host, err)
		} else if !voiceOnly && listErr == nil {
			if err := remoteWrite(ctx, s.host, s.dir+"/run/mirror/sea-"+myName(m)+".json", sea); err != nil {
				fmt.Fprintf(errOut, "sea not mirrored to %s (%s): %v\n", s.name, s.host, err)
			}
		}
	}
}

// marenList runs `maren list --json` by the maren beside this vessel (tests replace it).
var marenList = func(ctx context.Context) ([]byte, error) {
	exe, _ := os.Executable()
	return exec.CommandContext(ctx, filepath.Join(filepath.Dir(exe), "maren"), "list", "--json").Output()
}

// remoteWrite puts b at path on host at once (a .tmp moved) by the shell, so a sibling with an
// older vessel takes it too; its folder is there after the voice's mirror (tests replace it).
var remoteWrite = func(ctx context.Context, host, path string, b []byte) error {
	q := "'" + strings.ReplaceAll(path, "'", `'\''`)
	line := "cat > " + q + ".tmp' && mv " + q + ".tmp' " + q + "'"
	c := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", host, line)
	c.Stdin = bytes.NewReader(b)
	return c.Run()
}

// mirrorCmd is `vessel mirror <dir> <name>`: standard input becomes dir's run/mirror/<name>.log
// at once (a .tmp renamed), the other home name's voice, read for context, never into my voice.
func (a *app) mirrorCmd(args []string) error {
	if len(args) != 2 || args[1] != filepath.Base(args[1]) || strings.HasPrefix(args[1], ".") {
		return usageError{"vessel mirror <dir> <name>"}
	}
	path := filepath.Join(args[0], "run", "mirror", args[1]+".log")
	b, err := io.ReadAll(a.in)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path+".tmp", b, 0o644)
	}
	return cmp.Or(err, os.Rename(path+".tmp", path))
}

// followSiblings follows each sibling's voice until stopped, again a minute after a break (one
// log line when it is not reached).
func (a *app) followSiblings(ctx context.Context, dir string) (stop func()) {
	m, _ := vessel.Read(dir)
	ctx, stop = context.WithCancel(ctx)
	for _, s := range siblings(m) {
		go func() {
			for told := false; ctx.Err() == nil; time.Sleep(time.Minute) {
				err := followSibling(ctx, dir, myName(m), s)
				if err != nil && !told && ctx.Err() == nil {
					fmt.Fprintf(a.out, "%s sibling %s not reached: %v\n", time.Now().Format("15:04:05"), s.name, err)
				}
				told = err != nil
			}
		}()
	}
	return stop
}

// latePerson is the prefix of a sibling's "for <person>: ..." that came at t when my voice has a
// tell to the person after his latest line and before t ("" when not): it is still delivered.
func latePerson(dir string, t time.Time) string {
	m, err := vessel.Read(dir)
	if err != nil {
		return ""
	}
	if since := lastPerson(m.VoiceFile(dir), t); !since.IsZero() {
		if at := answeredAt(m.VoiceFile(dir), since); !at.IsZero() && at.Before(t) {
			return "late, " + personRef(m.PersonName()) + " already answered at " + at.Format("15:04:05") + ": "
		}
	}
	return ""
}

// hearVia puts the person's line v, said by a channel of a sibling's home (viaOf), in my own
// voice and inbox as his words, at the time he said it; one my voice has already is not put again.
// (His console writes to each home itself: its lines are not taken from a sibling.) One older than
// personWait (I slept) starts no turn: the sibling answers those itself, so it is a quiet line here.
func hearVia(dir string, v msg.Voice) error {
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	ls, _, err := msg.ReadVoice(m.VoiceFile(dir), 0)
	if err != nil || slices.ContainsFunc(ls, func(l msg.Voice) bool {
		return l.Time.Equal(v.Time) && isPerson(l.From) && l.About == v.About && l.Text == v.Text
	}) {
		return err
	}
	if at := v.Time.Local(); time.Since(at) > personWait {
		if err := msg.AppendVoice(m.VoiceFile(dir), at, msg.Message{Kind: v.Kind, From: personRole, To: m.Name, About: v.About, Text: v.Text}); err != nil {
			return err
		}
		return addInbox(filepath.Join(dir, "run", "quiet"), fmt.Sprintf("%s said %s at %s (the home he wrote to answers it): %s", personRef(m.PersonName()), v.About, at.Format("Mon 15:04"), v.Text))
	}
	_, err = appendWordsAt(v.Time.Local(), v.About, dir, string(v.Kind), v.Text, "")
	return err
}

// beatEvery is how often a home that follows a sibling's voice beats there; a beat older than
// beatOld (two missed) says it sleeps or is gone.
var beatEvery = time.Minute

const beatOld = 150 * time.Second

// beatRetry is how soon a beat that failed is tried again: a lid just opened has no network yet.
var beatRetry = 5 * time.Second

// beat writes the time to sibling s's run/mirror/<me>.beat now and each beatEvery until ctx ends;
// one that fails is tried again after beatRetry.
func beat(ctx context.Context, me string, s sibling) {
	for ctx.Err() == nil {
		next := beatEvery
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		if remoteWrite(c, s.host, s.dir+"/run/mirror/"+me+".beat", []byte(time.Now().Format(time.RFC3339)+"\n")) != nil {
			next = beatRetry
		}
		cancel()
		select {
		case <-ctx.Done():
		case <-time.After(next):
		}
	}
}

// beating: sibling sib's last beat here is young, by this machine's clock (the file's time, not
// what it says). One that never beat (an older vessel) counts as beating.
func beating(dir, sib string) bool {
	st, err := os.Stat(strings.TrimSuffix(mirrorOf(dir, sib), ".log") + ".beat")
	return err != nil || time.Since(st.ModTime()) < beatOld
}

// followSibling follows s's voice from the last id seen (run/sibling-<name>.at) and puts each
// line said to me in dir's inbox as a message from s, until the follow ends. Every line goes as
// it is into run/mirror/<s.name>.log (its only writer): context, read by siblingWords, never
// into my voice and never a message, so it starts no turn. Beside the follow it beats (beat).
func followSibling(ctx context.Context, dir, me string, s sibling) error {
	ctx, cancel := context.WithCancel(ctx)
	var beats sync.WaitGroup
	defer func() { cancel(); beats.Wait() }()
	mirror := filepath.Join(dir, "run", "mirror", s.name+".log")
	_ = os.MkdirAll(filepath.Dir(mirror), 0o755)
	f, err := os.OpenFile(mirror, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	at := filepath.Join(dir, "run", "sibling-"+s.name+".at")
	b, _ := os.ReadFile(at)
	after := cmp.Or(strings.TrimSpace(string(b)), "-1")
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	beats.Go(func() { beat(ctx, me, s) })
	go func() {
		err := remote(ctx, s.host, []string{"follow", s.dir, "--after", after, "--by", me}, nil, pw)
		pw.CloseWithError(err)
		done <- err
	}()
	sc := bufio.NewScanner(pr)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		id, line, _ := strings.Cut(strings.TrimRight(sc.Text(), "\r"), " ") // a pty ends lines with \r\n
		v, ok := msg.ParseVoice(line)
		if _, err := strconv.ParseInt(id, 10, 64); err != nil || !ok {
			continue // not a voice line (an older sibling's usage text on the pty): the last id stays
		}
		if _, ok := viaOf(v); ok {
			if err := hearVia(dir, v); err != nil {
				return err
			}
		} else if sameName(v.To, me) {
			text := relayText(v.From, s.name, v.Text)
			if strings.HasPrefix(v.Text, forPerson(personOf(dir))) {
				text = latePerson(dir, v.Time) + text
			}
			if err := deliver(dir, s.name, v.Kind, text); err != nil {
				return err
			}
		}
		if _, err := f.WriteString(line + "\n"); err != nil {
			return err
		}
		_ = os.WriteFile(at, []byte(id), 0o644)
	}
	cancel()
	pr.Close()
	return <-done
}
