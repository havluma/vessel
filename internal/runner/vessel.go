package runner

// vessel run|talk <dir>: the runner of a vessel (a folder with a vessel.toml, see
// havluma/vessel FORMAT.md). The agent looks: it gets read, grep and glob in its work
// folder and a `run` tool that refuses any command not in [allowed] commands; edit and write
// only when [allowed] files' write names globs, and only on those. The runner writes its
// words (voice.log, append-only) and its memory (the [content] memory file) for it.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/oar/cli"
	"github.com/havluma/vessel"
)

func (a *app) vessel(ctx context.Context, args []string) error {
	if len(args) > 0 && args[0] == "listen" {
		return a.listen(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "serve" {
		return a.vesselServe(ctx, args[1:])
	}
	if len(args) > 0 && args[0] == "pack" {
		return a.vesselPack(args[1:])
	}
	if len(args) == 0 || (args[0] != "run" && args[0] != "talk") {
		return usageError{"vessel run [--model m] [-v] <dir>"}
	}
	talk := args[0] == "talk"
	fs := a.flags(args[0])
	model, verbose := fs.String("model", "", "the model (default: the manifest's, else the settings')"), fs.Bool("v", false, "show tool calls")
	limit := fs.Duration("timeout", 0, "run: the most a round may take; past it, it stops with an error (0: no limit)")
	turnDir := fs.String("turn", "", "run: one turn of a conversation, from the turn folder its runner wrote (see package vessel, Turn)")
	inbox := fs.String("inbox", "", "talk: a folder of messages (*.md) that reach a running turn between its steps (removed once taken)")
	if err := parse(fs, args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageError{"vessel " + args[0] + " takes one folder"}
	}
	dir, _ := filepath.Abs(fs.Arg(0))
	if *turnDir != "" {
		if talk {
			return usageError{"--turn is for vessel run"}
		}
		return a.vesselTurn(ctx, dir, *turnDir)
	}
	if !talk && *limit > 0 { // a round never waits without end: the model and every command share its time
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *limit)
		defer cancel()
	}
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	cfg, err := a.vesselConfig(dir, m, *model)
	if err != nil {
		return err
	}
	var said int
	work := m.WorkDir(dir)
	g := oar.Guard{Root: work, Read: cfg.ReadDirs, Secrets: cfg.Secrets}
	cfg.Tools = vessel.Tools(dir, m, oar.Tools(g, cfg.Env, nil), &said)
	if slices.Contains(m.Acts, "say") {
		cfg.Tools = vessel.SayTo(cfg.Tools, func(_ context.Context, to, kind, text string) (string, error) { return a.say(dir, to, kind, text) })
	}
	cfg.NoKeep, cfg.Intro = true, vessel.Intro(dir, m)
	sess, err := oar.Open(ctx, cfg)
	if err != nil {
		return err
	}
	var c *cli.Chat
	note := func(s string) { fmt.Fprintln(a.errOut, s) }
	if talk {
		c = a.newChat(m.Name, "vessel-box.json")
		note = c.Note
	}
	var words func(oar.Event) // the model's words to the voice as they come, per turn
	newWords := func() { words = wordsTo(m.VoiceFile(dir), m.Name, time.Now().Format("20060102-150405.000")) }
	on := func(e oar.Event) {
		// a round shows each tool call (on stderr), so a slow one is seen working, not hung
		if (*verbose || !talk) && e.Type == oar.EventToolStart {
			note(fmt.Sprintf("· %s %s", e.Tool, oneLine(string(e.Args), 120)))
		}
		noteDoing(dir, e)
		words(e)
	}
	if !talk {
		start := time.Now()
		newWords()
		answer, err := sess.Turn(ctx, "Do your purpose now: one round. Look with your commands, compare with your memory, say what matters (say), update your memory (remember), then end with a short plain summary.", nil, on)
		words(oar.Event{Type: oar.EventMessageEnd})
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("vessel run: the round passed its time limit of %s after %s and was stopped (vessel run --timeout to give it more)", *limit, time.Since(start).Round(time.Second))
		}
		if said == 0 && err == nil {
			err = vessel.Say(dir, m, msg.Made, "", "a round ended without a word")
		}
		fmt.Fprintln(a.out, strings.TrimSpace(answer))
		return err
	}
	turn := func(ctx context.Context, p string) error {
		var add chan oar.Added
		if *inbox != "" {
			add = make(chan oar.Added)
			done := make(chan struct{})
			defer close(done)
			go watchTurn("", *inbox, add, func() {}, done)
		}
		newWords()
		answer, err := sess.Turn(ctx, p, add, on)
		words(oar.Event{Type: oar.EventMessageEnd})
		c.Say(strings.TrimSpace(answer))
		return err
	}
	return c.Loop(ctx, turn, func(err error) {
		if c.OnTerminal() { // a person at the box sees what failed; a pipe has never been told
			c.Note("vessel: " + err.Error())
		}
	})
}

// vesselConfig is the oar's configuration for a vessel in dir: the model (model, else the
// manifest's, else the settings'), the settings' credentials, read, grep and glob in its
// work folder (and its own folder, when it works elsewhere), its skills (skills/*/SKILL.md and
// */SKILL.md of the [content] skills folders, named in the prompt). The vessel's own tools and intro are added by the caller.
func (a *app) vesselConfig(dir string, m vessel.Manifest, model string) (oar.Config, error) {
	s, err := a.settings()
	if err != nil {
		return oar.Config{}, err
	}
	mod := vessel.ModelOf(m, model)
	// the vessel's own provider ([provider], [needs] url) serves its "provider/model" when the
	// settings do not name it: a vessel on a local model (Ollama, no key) needs no setup of its own
	if mod == m.Model {
		for name, p := range m.Providers() {
			if _, known := s.Providers[name]; !known {
				s.Providers = maps.Clone(s.Providers)
				if s.Providers == nil {
					s.Providers = map[string]oar.Provider{}
				}
				s.Providers[name] = p
			}
		}
	}
	cfg, err := a.config(cli.RunOptions{Dir: m.WorkDir(dir), Tools: "read,grep,glob", Model: mod, MaxSteps: m.MaxSteps()}, s)
	if err != nil {
		return cfg, err
	}
	if m.WorkDir(dir) != dir {
		cfg.ReadDirs = append(cfg.ReadDirs, dir)
	}
	cfg.MCP = m.MCP // [[mcp]]: its headers name env vars, read by the oar from this process's env
	cfg.Env = withoutMCPEnv(cfg.Env, m.MCP)
	// its own skills/ first, then the [content] skills folders: a name found twice is the first
	have := map[string]bool{}
	for _, root := range append([]string{"skills"}, m.Skills...) {
		if !filepath.IsAbs(root) {
			root = filepath.Join(dir, root)
		}
		found, _ := filepath.Glob(filepath.Join(root, "*", "SKILL.md"))
		for _, f := range found {
			if d := filepath.Dir(f); !have[filepath.Base(d)] {
				have[filepath.Base(d)] = true
				cfg.Skills = append(cfg.Skills, d)
			}
		}
	}
	return cfg, nil
}

// withoutMCPEnv is env (nil: this process's, without KeyEnvs) without the env vars the
// [[mcp]] headers name: only the oar's MCP client reads them, a tool's command never sees them.
func withoutMCPEnv(env []string, servers []oar.MCPServer) []string {
	if len(servers) == 0 {
		return env
	}
	if env == nil {
		env = oar.WithoutKeys(os.Environ())
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.ContainsFunc(servers, func(s oar.MCPServer) bool {
			for _, v := range s.Headers {
				if strings.EqualFold(v, name) {
					return true
				}
			}
			return false
		}) {
			out = append(out, kv)
		}
	}
	return out
}
