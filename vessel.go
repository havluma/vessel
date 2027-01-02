// Package vessel reads a vessel's manifest (vessel.toml, see FORMAT.md) and writes its voice
// (voice.log: carrier message lines, append-only). It is the one reader of a vessel: the vessel
// command's `vessel run|talk` and any other runner or program that looks at a vessel share it,
// so a vessel is read and heard the same way by all of them.
package vessel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
)

// Manifest is what a runner needs from vessel.toml. Of the inline tables only [allowed]
// files' write is read; the runner that needs another reads the file itself.
type Manifest struct {
	Name, Kind, Purpose string
	Runner, Model       string // [needs] runner and model ("default": the runner's settings decide)
	URL                 string // [needs] url: the endpoint of a "provider/model" the runner's settings do not name (a local Ollama)
	// Provider is [provider]: the provider of its "provider/model" when the runner's settings
	// do not name it (protocol, url, key_env, max_tokens_field, tools, [provider.header]).
	Provider      oar.Provider
	Memory, Voice string   // [content] memory and voice, relative to the folder
	Self          string   // [content] self: its own words about who it is ("": PURPOSE.md)
	Skills        []string // [content] skills: folders of skills/*/SKILL.md, relative to the folder (absolute allowed)
	Steps         int      // [needs] steps: model calls in one turn at most (0: DefaultSteps)
	Repos         []string // [needs] repos: the repos it works on
	Commands      []string // [allowed] commands
	Acts          []string // [allowed] acts
	// Work is [vessel] work: the folder it works in when that is not its own (a worktree its
	// parent made; its state stays in its own folder). "": its own folder.
	Work string
	// Write is [allowed] files' write: globs, relative to its work folder, of the files its
	// edit and write tools may change (none: it only looks).
	Write []string
	// Read, Protect, Secrets and Trusted are [allowed] files' read, protect, secrets and
	// trusted: a deckhand's guard (oar.Config's fields; its Write are absolute folders).
	Read, Protect, Secrets, Trusted []string
	// Limit is [needs] limit, the most seconds of a deckhand's turn; MaxTokens [needs] max_tokens.
	Limit, MaxTokens int
	// Listen is [listen]: its ears (see listen.go).
	Listen Listen

	Anchors, Marks string // [content] anchors and marks (a harbor's: kept word for word at a rest)
	// SharedMemory is [memory] shared = true: its folder, a git repo with a remote, pulls before
	// each turn and commits and pushes its memory after (several homes share one memory).
	SharedMemory bool
	// Person is [vessel] person: the name of the person a harbor answers, as its inbox lines
	// ("<person>: <text>"), its intro and its answer texts say it ("": DefaultPerson; see PersonName).
	Person string
	// Tidewater is [vessel] tidewater = true: a live vessel with nothing to do gives itself the next link of its thought at once.
	Tidewater bool
	// TidewaterModel is [vessel] tidewater_model: the model of a tidewater link (else Model).
	TidewaterModel string
	// TidewaterWatch is [tidewater] watch: globs (relative to its folder) of what a tidewater link looks at; while none changed since the last empty link, the next is skipped (none: every link runs).
	TidewaterWatch []string
	// Siblings is [collective] siblings: harbors on other machines, "<name> = <ssh host>:<folder>";
	// As is [collective] as: this harbor's name to them.
	Siblings []string
	As       string
	// DeckhandGit is [deckhand] git_name, git_email and git_url_prefix: the git identity a
	// harbor's deckhands commit with (none: git's own config applies).
	DeckhandGit DeckhandGit
	// Window is [window]: the private chat page a live vessel opens for its person (none: no page).
	Window Window
	// Every is [every]: commands a live vessel runs on their own clock, with no turn (by name).
	Every []Every
	// MCP is [[mcp]]: MCP servers its turns get (name, url, allow, headers = { "<header>" = "<NAME of an env var>" }:
	// names only, never a secret's value).
	MCP []oar.MCPServer
}

// DefaultPerson is the person's name when [vessel] person is not set.
const DefaultPerson = "captain"

// PersonName is the name of the person the vessel answers: [vessel] person, else DefaultPerson.
func (m Manifest) PersonName() string {
	if p := strings.TrimSpace(m.Person); p != "" {
		return p
	}
	return DefaultPerson
}

// DeckhandGit is the git identity of a harbor's deckhands: Name and Email (both, else none is
// set), in clones whose remote URL starts with URLPrefix ("": in every repo).
type DeckhandGit struct {
	Name, Email, URLPrefix string
}

// Window is [window]: Addr, the loopback address the page listens on ("127.0.0.1:8377"), and
// Login, the one Tailscale login it lets in.
type Window struct{ Addr, Login string }

// Every is one [every] entry: `name = { run = "<cmd>", every = "30m" }` (every: 1m at least).
type Every struct {
	Name, Run string
	Every     time.Duration
}

// tomlStr is a string: """several lines""" (taken as written) or "one line".
const tomlStr = `"""[\s\S]*?"""|"(?:[^"\\]|\\.)*"`

var (
	tomlComment = regexp.MustCompile(`(` + tomlStr + `)|#[^\n]*`) // a string, or a comment to drop
	tomlLine    = regexp.MustCompile(`(?m)^\s*\[(\[[\w. -]+\]|[\w. -]+)\]\s*$|^\s*([\w-]+)\s*=\s*(` + tomlStr + `|\[(?:` + tomlStr + `|[^\]"])*\]|\{(?:` + tomlStr + `|[^}"])*\}|\d+\b|true\b|false\b)`)
	tomlPair    = regexp.MustCompile(`("[^"\\]*"|[\w-]+)\s*=\s*(` + tomlStr + `|\[(?:` + tomlStr + `|[^\]"])*\])`) // in an inline table
	tomlString  = regexp.MustCompile(tomlStr)
)

// Read reads the manifest of the vessel in dir: "table.name" with a string or a list of
// strings as value. A vessel needs a name and a purpose. A folder with only PURPOSE.md is a
// vessel too: its name is the folder's, its purpose the first line of PURPOSE.md, its memory
// memory.md, and it has no acts or commands.
func Read(dir string) (Manifest, error) {
	b, err := os.ReadFile(filepath.Join(dir, "vessel.toml"))
	if errors.Is(err, os.ErrNotExist) {
		if p, perr := os.ReadFile(filepath.Join(dir, "PURPOSE.md")); perr == nil {
			abs, _ := filepath.Abs(dir)
			for _, l := range strings.Split(string(p), "\n") {
				if l = strings.TrimSpace(strings.TrimLeft(l, "# ")); l != "" {
					return Manifest{Name: filepath.Base(abs), Purpose: l, Memory: "memory.md"}, nil
				}
			}
			return Manifest{}, errors.New("not a vessel: PURPOSE.md is empty")
		}
	}
	if err != nil {
		return Manifest{}, fmt.Errorf("not a vessel (no vessel.toml or PURPOSE.md): %w", err)
	}
	vals, table, arrays := map[string][]string{}, "", map[string]int{}
	for _, l := range tomlLine.FindAllStringSubmatch(tomlComment.ReplaceAllString(string(b), "$1"), -1) {
		if l[1] != "" {
			table = l[1]
		}
		if a, ok := strings.CutPrefix(l[1], "["); ok { // [[mcp]]: its tables are mcp.0, mcp.1, ...
			a = strings.TrimSuffix(a, "]")
			table = a + "." + strconv.Itoa(arrays[a])
			arrays[a]++
		}
		if l[3] == "true" || l[3] == "false" {
			vals[table+"."+l[2]] = []string{l[3]}
		}
		if n, err := strconv.Atoi(l[3]); err == nil {
			vals[table+"."+l[2]] = []string{strconv.Itoa(n)}
		}
		if strings.HasPrefix(l[3], "{") { // files = { write = [...] }: allowed.files.write
			for _, p := range tomlPair.FindAllStringSubmatch(l[3], -1) {
				if strings.HasPrefix(p[1], `"`) { // headers = { "X-Key" = "NAME" }
					p[1] = p[1][1 : len(p[1])-1]
				}
				for _, q := range tomlString.FindAllString(p[2], -1) {
					u := unquote(q)
					vals[table+"."+l[2]+"."+p[1]] = append(vals[table+"."+l[2]+"."+p[1]], u)
				}
			}
			continue
		}
		for _, q := range tomlString.FindAllString(l[3], -1) {
			u := unquote(q)
			vals[table+"."+l[2]] = append(vals[table+"."+l[2]], u)
		}
	}
	one := func(k string) string { return strings.Join(vals[k], "") }
	m := Manifest{
		Name: one("vessel.name"), Kind: one("vessel.kind"), Purpose: one("vessel.purpose"),
		Runner: one("needs.runner"), Model: one("needs.model"), URL: one("needs.url"),
		Memory: one("content.memory"), Voice: one("content.voice"), Self: one("content.self"),
		Anchors: one("content.anchors"), Marks: one("content.marks"),
		Repos: vals["needs.repos"], Commands: vals["allowed.commands"], Acts: vals["allowed.acts"],
		Skills: vals["content.skills"], Work: one("vessel.work"), Write: vals["allowed.files.write"],
		Read: vals["allowed.files.read"], Protect: vals["allowed.files.protect"], Secrets: vals["allowed.files.secrets"],
		Trusted: vals["allowed.files.trusted"], SharedMemory: one("memory.shared") == "true",
		Person:    one("vessel.person"),
		Tidewater: one("vessel.tidewater") == "true", TidewaterModel: one("vessel.tidewater_model"), TidewaterWatch: vals["tidewater.watch"],
		Siblings: vals["collective.siblings"], As: one("collective.as"),
		DeckhandGit: DeckhandGit{Name: one("deckhand.git_name"), Email: one("deckhand.git_email"), URLPrefix: one("deckhand.git_url_prefix")},
		Window:      Window{Addr: one("window.addr"), Login: one("window.login")},
	}
	m.Limit, _ = strconv.Atoi(one("needs.limit"))
	m.MaxTokens, _ = strconv.Atoi(one("needs.max_tokens"))
	m.Listen = Listen{Model: one("listen.model"), Prompt: one("listen.prompt"), About: one("listen.about"),
		Skip: vals["listen.skip"], Voices: vals["listen.voices"]}
	m.Steps, _ = strconv.Atoi(one("needs.steps"))
	m.Provider = oar.Provider{Protocol: one("provider.protocol"), URL: one("provider.url"), KeyEnv: one("provider.key_env"),
		MaxTokensField: one("provider.max_tokens_field"), Tools: one("provider.tools")}
	for k := range vals {
		if h, ok := strings.CutPrefix(k, "provider.header."); ok {
			if m.Provider.Header == nil {
				m.Provider.Header = map[string]string{}
			}
			m.Provider.Header[h] = one(k)
		}
	}
	for k := range vals {
		if n, ok := strings.CutSuffix(strings.TrimPrefix(k, "every."), ".run"); ok && strings.HasPrefix(k, "every.") {
			d, err := time.ParseDuration(one("every." + n + ".every"))
			if err != nil || d < time.Minute {
				return m, fmt.Errorf("%s: [every] %s needs every = a duration of 1m or more, like \"30m\"", filepath.Join(dir, "vessel.toml"), n)
			}
			m.Every = append(m.Every, Every{n, one(k), d})
		}
	}
	slices.SortFunc(m.Every, func(a, b Every) int { return strings.Compare(a.Name, b.Name) })
	for i := range arrays["mcp"] {
		t := "mcp." + strconv.Itoa(i) + "."
		s := oar.MCPServer{Name: one(t + "name"), URL: one(t + "url"), Allow: vals[t+"allow"]}
		for k := range vals {
			if h, ok := strings.CutPrefix(k, t+"headers."); ok {
				if s.Headers == nil {
					s.Headers = map[string]string{}
				}
				s.Headers[h] = one(k)
			}
		}
		m.MCP = append(m.MCP, s)
	}
	var missing []string
	if m.Name == "" {
		missing = append(missing, "name")
	}
	if m.Purpose == "" {
		missing = append(missing, "purpose")
	}
	if len(missing) > 0 {
		return m, fmt.Errorf("%s: [vessel] has no %s (it needs name and purpose)", filepath.Join(dir, "vessel.toml"), strings.Join(missing, " and no "))
	}
	return m, nil
}

// DefaultSteps is how many model calls a vessel's turn makes at most when [needs] steps
// says nothing.
const DefaultSteps = 40

// MaxSteps is the most model calls of one turn: [needs] steps, else DefaultSteps.
func (m Manifest) MaxSteps() int {
	if m.Steps > 0 {
		return m.Steps
	}
	return DefaultSteps
}

// VoiceFile is where the vessel in dir says what it says: [content] voice, else voice.log.
func (m Manifest) VoiceFile(dir string) string {
	if m.Voice == "" {
		return filepath.Join(dir, "voice.log")
	}
	return filepath.Join(dir, filepath.FromSlash(m.Voice))
}

// VoiceMax is the longest text of one voice line, in bytes.
const VoiceMax = 4000

// Say appends one message from the vessel (m.Name is the speaker) to its voice file, as a
// carrier message line (havluma/vessel FORMAT.md). A text longer than VoiceMax is cut.
func Say(dir string, m Manifest, kind msg.Kind, about, text string) error {
	return SayAt(dir, m, time.Now(), kind, about, text)
}

// SayKinds are the kinds of a message one vessel says to another (vessel say --as).
var SayKinds = []msg.Kind{msg.Ask, msg.Tell, msg.Ripple, msg.Done, msg.Unsure}

// KindOf is the say kind k names ("" is tell; the voice words made, state, learned, need, needs, asks are aliases); ok is false for another word.
func KindOf(k string) (msg.Kind, bool) {
	if k = strings.ToLower(strings.TrimSpace(k)); k == "" {
		return msg.Tell, true
	}
	for _, s := range SayKinds {
		if string(s) == k {
			return s, true
		}
	}
	switch k {
	case "made":
		return msg.Done, true
	case "state", "learned":
		return msg.Tell, true
	case "need", "needs", "asks":
		return msg.Ask, true
	}
	return "", false
}

// SayAt is Say at the time t.
func SayAt(dir string, m Manifest, t time.Time, kind msg.Kind, about, text string) error {
	text = strings.TrimSpace(text)
	if len(text) > VoiceMax {
		cut := VoiceMax
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	if err := msg.AppendVoice(m.VoiceFile(dir), t, msg.Message{Kind: kind, From: m.Name, About: about, Text: text}); err != nil {
		return err
	}
	if kind != msg.Words { // a living vessel's last line: lists read it; the harbor hears the sea
		line, _, _ := strings.Cut(text, "\n")
		SetState(dir, string(kind)+": "+line)
		if h := os.Getenv("VESSEL_HARBOR"); h != "" && isDir(filepath.Join(h, "run")) {
			_ = os.WriteFile(filepath.Join(h, "run", HearPoke), nil, 0o644)
		}
	}
	Poke(dir)
	return nil
}

// StateFile (in run/) is a living vessel's state, one line "<time> <what it does>": the last
// thing it said (not its words), or its live loop's "turn: <message>" and "waits".
const StateFile = "state"

// SetState writes the state of the vessel in dir (only a living one: its run folder is there).
func SetState(dir, what string) {
	if run := filepath.Join(dir, "run"); isDir(run) {
		_ = os.WriteFile(filepath.Join(run, StateFile), []byte(time.Now().Format(time.RFC3339)+" "+what+"\n"), 0o644)
	}
}

// State is the state line of the vessel in dir ("" none).
func State(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "run", StateFile))
	return strings.TrimSpace(string(b))
}

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }
