// Package runner is the vessel command's runner of vessels, on the oar (havluma/oar) as its
// engine: vessel run|talk|listen|serve|pack <dir>. It reads the oar's settings and login (the
// oar's folder, as oar run does) through the oar's package cli.
package runner

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/havluma/oar"
	"github.com/havluma/oar/cli"
)

// Commands are the commands this package runs.
var Commands = []string{"run", "talk", "listen", "serve", "pack", "live", "hear", "up", "revive", "end", "wash", "say", "install", "wake", "spawn", "rest"}

// Usage is their part of the vessel command's usage.
const Usage = `  run [--model m] [--timeout d] [-v] <dir>
                                 one round of a vessel (vessel.toml, PURPOSE.md, memory,
                                 voice.log): it looks with its allowed commands only, changes
                                 only the files [allowed] files' write names, speaks and
                                 remembers; past --timeout (default: none) it stops with an error
  run --turn <folder> <dir>      one turn of a vessel's whole conversation, as its runner
                                 wrote it in folder (turn.json; events and result there)
  talk [--model m] [-v] [--inbox d] <dir>
                                 a chat with the vessel, with the same tools; --inbox: a
                                 folder of messages (*.md) that reach a running turn between
                                 its steps (removed once taken)
  listen <dir> [--since t]       what the vessel has said (voice.log), since a time, a day
                                 or 2h ago
  serve [--model m] [--cert f --key f] [--addr a] <dir>
                                 the vessel's opens over HTTP on $PORT (default 8080), as its
                                 [open.<name>] tables declare them (built in: kind "say",
                                 a message in, the reply out); GET /healthz is always open,
                                 every other path is 404
  pack <dir> [--registry r] [--repo r] [--tag t] [--out d] [--runner d]
                                 the vessel as a linux/amd64 image that serves it: pushed to
                                 the registry (REGISTRY_TOKEN) as :<git short sha>-<6 hex of
                                 the runner's hash> (so a new runner is a new tag) and
                                 :latest, or written as an OCI layout (--out); --repo: the
                                 repository in the registry (default: the vessel's name)
  live <dir> [turn command...]   the vessel lives as a process of its own (run/live.lock): a
                                 message in run/inbox makes a turn of vessel talk (or of the
                                 turn command); ends on run/live.stop; [listen] hears first
  revive <harbor-dir>            up for the harbor and each vessel of its sea that has a dead
                                 run/live.lock and a message waiting (after a machine restart)
  up <dir>                       the vessel lives: vessel live, started when it does not
  end <dir>                      the vessel ends after its turn: a last turn, learned lines
                                 to its parent (run/parent), archived when in $VESSEL_SEA (a
                                 deckhand whose report reached its parent: washed)
  wash <dir>                     a deckhand that ended (no run/live.lock, state made: or
                                 stuck:) goes, folder and all; anything else is refused
  say <to> [--as kind] <text>    $VESSEL_NAME's message to the vessel to (its run/inbox, then
                                 vessel up): a child to its parent only, a keeper to keepers,
                                 its children and harbor ($VESSEL_HARBOR); never captain
  install <parent-dir> <staged>  the parent's act: staged into its own or its child's folder
  install --skill <dir> [skill]  staged/<skill> into skills/ (.prev kept); _all: harbor only
  wake <dir> --in 2m | --at 17:00 | --when-cmd "<cmd>" | --for <child> [--then text]
                                 a wait (run/waits.json); when over, its message is a turn
  wake <dir> --cancel <id> | --list   drop a wait, or print the pending ones
  spawn <staged> <dir> [--parent p]
                                 the staged folder becomes the vessel dir (its parent p) and
                                 lives; kind "deckhand": whole oar turns, a kept conversation,
                                 its report line to its parent when it ends
  rest <dir>                     a harbor (kind harbor) rests at its next turn: its
                                 conversation compacted, anchors and keep marks kept
  append [--via <channel>] [--key <id>] <dir> <kind> <text|--file ->
                                 the captain's words to the vessel: its run/inbox ("(id <id>)",
                                 "<person>: <text>") and its voice; prints the id (kind words: tell);
                                 --via: the channel they came by; --key: its own id of them,
                                 taken once
  follow <dir> [--after <id>] [--last n]
                                 its voice as "<id> <line>" from after id (or the last n
                                 messages), then each new line; a harbor's answer says re: <id>
  follow <dir> --talk [--after <place>] [--last n]
                                 for a channel: only the conversation with the captain, from this
                                 home and its siblings' mirrors, as JSON lines {"place", "me",
                                 "time", "text", "via"}; {} every 10 s: it lives
  mirror <dir> <name>            standard input becomes run/mirror/<name>.log: another home's
                                 whole voice (it pushes it at each turn end and after
                                 an answer to the person), for context
  job <vessel>/run/jobs/<id>     runs a turn's long bash call; when it went away from the
                                 turn, its result comes to run/inbox as news
  hear <dir>                     its ears, one pass: the lines its siblings said since its
                                 cursor that touch its purpose ([listen] model judges), into
                                 run/inbox verbatim with why; cost in run/hear.log
  These run on the oar: its settings and login (oar login, oar status).
`

// ErrUsage marks a command called wrong.
var ErrUsage = errors.New("usage")

// Run runs the command cmd (one of Commands) with args on the process's streams.
func Run(cmd string, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	a := &app{in: os.Stdin, out: os.Stdout, errOut: os.Stderr, env: os.Getenv, environ: os.Environ(), stdinIsTerminal: cli.IsTerminal(os.Stdin)}
	err := a.run(ctx, cmd, args)
	var u usageError
	var ou cli.UsageError
	if errors.As(err, &u) || errors.As(err, &ou) {
		return fmt.Errorf("%w: %s", ErrUsage, err.Error())
	}
	return err
}

// app is one run of a command: its streams and environment (tests give their own, and a
// fake model).
type app struct {
	in          io.Reader
	out, errOut io.Writer
	env         func(string) string
	environ     []string
	// stdinIsTerminal: a person types on stdin (no prompt is piped in).
	stdinIsTerminal bool
	// client, when set, is the model every run talks to (tests).
	client oar.Model
	// ready, when set, is told where serve listens (tests).
	ready func(addr string)
	// empty: the last ownTurn said nothing ("·", "quiet" or no text) and no word of its own.
	empty bool
	// acted: the running ownTurn's turn called a tool (a person-lane turn's calls are not its own).
	acted *atomic.Bool
	// cause: "by: ..." of the inbox the running ownTurn took ("" none), in its turn's About.
	cause string
	// thread: "re: N" the running ownTurn descends from (its inbox, or run/thread a chore staged; "" none).
	thread string
	// lane: a person-lane turn (vessel_lane.go): its own history and turn folder, its thread its re.
	lane bool
	// byPerson: the running ownTurn began with the person's own words (their message came first).
	byPerson bool
}

func (a *app) run(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "listen":
		return a.listen(ctx, args)
	case "serve":
		return a.vesselServe(ctx, args)
	case "pack":
		return a.vesselPack(args)
	case "live":
		return a.live(ctx, args)
	case "hear":
		return a.hear(ctx, args)
	case "up":
		return a.up(args)
	case "revive":
		return a.revive(args)
	case "end":
		return a.endCmd(ctx, args)
	case "wash":
		return a.washCmd(args)
	case "say":
		return a.sayCmd(args)
	case "install":
		return a.installCmd(args)
	case "wake":
		return a.wakeCmd(args)
	case "spawn":
		return a.spawnCmd(args)
	case "rest":
		return a.restCmd(args)
	case "append":
		return a.appendCmd(args)
	case "follow":
		return a.followCmd(ctx, args)
	case "mirror":
		return a.mirrorCmd(args)
	case "job":
		return a.job(args)
	}
	return a.vessel(ctx, append([]string{cmd}, args...))
}

// oarCLI is the oar's command with this run's streams (its settings, config and chat).
func (a *app) oarCLI() *cli.App {
	return cli.New(a.in, a.out, a.errOut, a.env, a.environ, a.stdinIsTerminal, a.client)
}

func (a *app) settings() (cli.Settings, error) { return a.oarCLI().Settings() }

func (a *app) config(o cli.RunOptions, s cli.Settings) (oar.Config, error) {
	return a.oarCLI().Config(o, s)
}

func (a *app) newChat(from, boxFile string) *cli.Chat { return a.oarCLI().NewChat(from, boxFile) }

// usageError: the command was called wrong.
type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

// flags is a flag set that writes to the command's stderr.
func (a *app) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("vessel "+name, flag.ContinueOnError)
	fs.SetOutput(a.errOut)
	return fs
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return usageError{err.Error()}
	}
	return nil
}

// oneLine is s on one line, at most n bytes.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		cut := n
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}
