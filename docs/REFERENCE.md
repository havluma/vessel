# vessel API reference

Every exported name of the packages `github.com/havluma/vessel`, `.../open`, `.../pack` and the
example package `.../examples/fardluma`, grouped by topic, one line each: name, signature, meaning
(from its doc comment). Source of truth: `go doc -all <package>`. Then the `vessel` command's
commands, flags and the environment variables the code reads. `internal/runner` is not API.

## Package vessel: the manifest

- `Manifest` — `type Manifest struct{...}` — what a runner needs from vessel.toml (see its field docs and FORMAT.md).
- `Read` — `func Read(dir string) (Manifest, error)` — reads the manifest in dir; a folder with only PURPOSE.md is a vessel too.
- `Manifest.Hears` — `func (m Manifest) Hears() bool` — whether the vessel has ears (`[listen]`).
- `Manifest.MaxSteps` — `func (m Manifest) MaxSteps() int` — most model calls of one turn: `[needs] steps`, else `DefaultSteps`.
- `Manifest.ModelName` — `func (m Manifest) ModelName() string` — the model vessel.toml names, `DefaultModel` when none or "default".
- `Manifest.Providers` — `func (m Manifest) Providers() map[string]oar.Provider` — providers the vessel brings for its own model (`[provider]`, `[needs] url`); nil: none.
- `Manifest.VoiceFile` — `func (m Manifest) VoiceFile(dir string) string` — where the vessel speaks: `[content] voice`, else voice.log.
- `Manifest.WorkDir` — `func (m Manifest) WorkDir(dir string) string` — the folder it works in: `[vessel] work`, else dir.
- `Listen` — `type Listen struct{ Model, Prompt, About string; Skip, Voices []string }` — `[listen]`: the ears' model, instruction, skipped kinds and heard vessels.
- `Every` — `type Every struct{ Name, Run string; Every time.Duration }` — one `[every]` entry: a command on its own clock (1m at least).
- `DeckhandGit` — `type DeckhandGit struct{ Name, Email, URLPrefix string }` — the git identity deckhands commit with, in clones whose remote starts with URLPrefix.
- `DefaultModel` — `const DefaultModel = oar.DefaultFamily` — the model of a vessel that names none.
- `DefaultSteps` — `const DefaultSteps = 40` — model calls of a turn at most when `[needs] steps` says nothing.
- `ModelOf` — `func ModelOf(m Manifest, override string) string` — the model a runner uses: override, else the manifest's, aliases made model ids.

## Package vessel: what a runner gives the agent

- `Intro` — `func Intro(dir string, m Manifest) string` — the system prompt: who it is, purpose, own words, memory, last words.
- `IntroWith` — `func IntroWith(dir string, m Manifest, hands string) string` — Intro with what its tools may do, in its own words.
- `StableIntro` — `func StableIntro(dir string, m Manifest) string` — Intro for a kept conversation, the same each turn so the prompt cache holds.
- `Tools` — `func Tools(dir string, m Manifest, base []oar.Tool, said *int) []oar.Tool` — the vessel's tools: run (allowed commands), edit/write (allowed files), say, remember.
- `SayTo` — `func SayTo(tools []oar.Tool, send func(ctx context.Context, to, kind, text string) (string, error)) []oar.Tool` — gives the say tool a recipient: with to, the text goes through send.
- `CommandAllowed` — `func CommandAllowed(patterns []string, command string) string` — why a command may not run ("" when it may): every part must match a pattern or only read.
- `Writable` — `func Writable(work string, globs []string, p string) bool` — whether p is inside work and matches one of globs (`*`, `**`).
- `ReadVerbs` — `const ReadVerbs` — the read-only verbs that always pass (ls, cat, grep, ...).

## Package vessel: voice and state

- `Say` — `func Say(dir string, m Manifest, kind msg.Kind, about, text string) error` — appends one carrier message line to the voice file (cut at `VoiceMax`).
- `SayAt` — `func SayAt(dir string, m Manifest, t time.Time, kind msg.Kind, about, text string) error` — Say at time t.
- `VoiceMax` — `const VoiceMax = 4000` — the longest text of one voice line, in bytes.
- `VoiceKinds` — `var VoiceKinds map[string]msg.Kind` — the kinds a vessel may say (need, ask, learned, made, state; old names needs, asks).
- `SayKinds` — `var SayKinds []msg.Kind` — kinds of a message one vessel says to another (ask, tell, ripple, done, unsure).
- `KindOf` — `func KindOf(k string) (msg.Kind, bool)` — the say kind k names ("" is tell); false for another word.
- `State` — `func State(dir string) string` — the state line of the vessel in dir ("" none).
- `SetState` — `func SetState(dir, what string)` — writes the state of a living vessel (its run folder is there).
- `StateFile` — `const StateFile = "state"` — the state file in run/: "<time> <what it does>".
- `StateAbout` — `const StateAbout = "state"` — what a state line is about.

## Package vessel: the sea (siblings' voices) and ears

- `ReadSea` — `func ReadSea(files map[string]string, c Cursor, fresh bool) ([]msg.Voice, error)` — the whole lines said after the cursor, oldest first; moves the cursor.
- `Cursor` — `type Cursor map[string]Mark` — where a reader of the sea is, by speaker; kept as JSON.
- `LoadCursor` — `func LoadCursor(path string) (c Cursor, ok bool)` — reads a kept cursor; ok false when none yet.
- `Cursor.Save` — `func (c Cursor) Save(path string) error` — keeps the cursor at path.
- `Mark` — `type Mark struct{ Off int64; Last time.Time }` — position in one voice file: bytes read and time of the last line.
- `Voices` — `func Voices(dir string, m Manifest) map[string]string` — the voice files the vessel hears, by speaker's folder name.
- `Poke` — `func Poke(dir string)` — leaves `HearPoke` in the run folder of each sibling that hears dir.
- `HearPoke` — `const HearPoke = "hear.poke"` — the file that wakes a listening vessel's live process.

## Package vessel: waits

- `Wait` — `type Wait struct{...}` — one wait (run/waits.json): a time, a command whose output changes, or a child that ends.
- `AddWait` — `func AddWait(dir string, w Wait) (Wait, error)` — keeps a new wait and gives it its number.
- `Waits` — `func Waits(dir string) (ws []Wait)` — the open waits of the vessel in dir.
- `ChangeWaits` — `func ChangeWaits(dir string, change func([]Wait) []Wait) error` — changes the open waits (no lock).
- `Wait.Message` — `func (w Wait) Message(why string) string` — what the vessel gets when w is over because of why.
- `Wait.Words` — `func (w Wait) Words() string` — what w waits for, in words.
- `ParseTime` — `func ParseTime(s string, now time.Time) (time.Time, error)` — a time from now: 2h, 90m, or 17:00.

## Package vessel: a turn's folder (whole-conversation turns)

- `Turn` — `type Turn struct{...}` — what one turn works with: prompt, folders, lines (as oar.Config), conversation file, runner tools.
- `TurnTool` — `type TurnTool struct{ Name, Description string; InputSchema json.RawMessage; Argv []string; Act string }` — a runner tool run as a command; Act gates it on `[allowed] acts`.
- `TurnJobs` — `type TurnJobs struct{ Dir string; After time.Duration; Runner []string }` — oar.Jobs as a turn file has them.
- `TurnSerial` — `type TurnSerial struct{ Lock string; Free []string; Acts string; Wait time.Duration }` — the lock that holds changing calls one at a time.
- `TurnLine` — `type TurnLine struct{ Event, Trace json.RawMessage }` — one line of events.jsonl.
- `TurnResult` — `type TurnResult struct{ Final, Error string; NotStarted, Limit bool }` — how a turn ended.
- `Added` — `type Added struct{ ID, Text string }` — a message added to the running turn.
- `WriteTurn` — `func WriteTurn(folder string, t Turn) error` — writes the turn file (folder made when missing).
- `ReadTurn` — `func ReadTurn(folder string) (Turn, error)` — reads the turn file.
- `AddToTurn` — `func AddToTurn(folder string, a Added) error` — adds a message to the running turn.
- `StopTurn` — `func StopTurn(folder string) error` — asks the running turn to stop.
- `WriteResult` — `func WriteResult(folder string, r TurnResult) error` — writes how the turn ended (at once, never half).
- `ReadResult` — `func ReadResult(folder string) (TurnResult, error)` — reads how the turn ended (an error while it has not).
- `TurnFile`, `AddFile`, `StopFile`, `EventsFile`, `ResultFile` — `const` (turn.json, add.jsonl, stop, events.jsonl, result.json) — the files of a turn's folder.

## Package open: the HTTP frame

- `Frame` — `type Frame struct{ Dir; Manifest; Config; Env; Record; Now }` — what the frame needs to open a vessel.
- `Frame.Handler` — `func (f Frame) Handler() (http.Handler, error)` — the declared opens plus GET /healthz; 404 elsewhere; an error when an open cannot open.
- `Frame.HandlerOf` — `func (f Frame) HandlerOf(opens []Open) (http.Handler, error)` — Handler of opens a program declares itself.
- `Open` — `type Open struct{ Name, Kind string; Public bool; Token, Path string; Limits Limits; Settings map[string]string }` — one declared way in, `[open.<Name>]`.
- `Limits` — `type Limits struct{ Size int64; Rate int; Per, Time time.Duration }` — an open's limits; zero: none.
- `Read` — `func Read(dir string) ([]Open, error)` — the opens in dir's vessel.toml, sorted and checked.
- `Parse` — `func Parse(toml string) ([]Open, error)` — Read of the text of a vessel.toml.
- `Options` — `type Options struct{ Addr, CertFile, KeyFile string; Ready func(addr string) }` — where and how to listen.
- `Serve` — `func Serve(ctx context.Context, h http.Handler, o Options) error` — serves h until ctx ends.

## Package open: kinds

- `Kind` — `type Kind struct{ New func(v Vessel) (http.Handler, error); Limited func(w http.ResponseWriter, r *http.Request, why string) }` — the code of an open's form.
- `Vessel` — `type Vessel struct{ Dir; Manifest; Config; Env; Open }` — what a kind's code gets.
- `Register` — `func Register(name string, k Kind)` — makes a kind known (before the frame starts).
- `Kinds` — `func Kinds() []string` — names of the known kinds, sorted.
- `Say` — `func Say(run Runner) Kind` — kind say: POST a carrier message, the reply out; nil run: `Session`.
- `Voice` — `func Voice() Kind` — kind voice: GET the voice as Server-Sent Events.
- `Runner` — `type Runner func(ctx context.Context, line string) (string, error)` — answers one message with the vessel's reply.
- `Session` — `func Session(dir string, base oar.Config) Runner` — the Runner with the oar in this process, a fresh session per message.
- `Follow` — `func Follow(file func(*http.Request) string) http.Handler` — Server-Sent Events of an append-only file.
- `FollowEvery` — `const FollowEvery = 200 * time.Millisecond` — how often a followed file is looked at.
- `SayTime` — `const SayTime = 4 * time.Minute` — the most one say message may take when the limits give no time.

## Package pack: container image

- `Pack` — `func Pack(o Options) (Result, error)` — builds the image and pushes it, or writes it as a layout.
- `Options` — `type Options struct{ Folder, Registry, Token, Repo, Tag, Out, Runner string; Log io.Writer }` — what to pack and where it goes.
- `Result` — `type Result struct{ Digest string; Refs []string; Runner string }` — what came of it.
- `RunnerPath`, `FolderPath` — `const` ("/runner", "/vessel") — where the runner and the folder are in the image.
- `Entrypoint` — `var Entrypoint = []string{RunnerPath, "serve", FolderPath}` — the image's entrypoint.
- `RegistryUser` — `const RegistryUser` — the user name that goes with a registry access token.

## Package fardluma (example: open kind `pages`)

- `Kind` — `func Kind() vopen.Kind` — the open kind of the pages: New, and the calm page over a limit.
- `New` — `func New(v vopen.Vessel) (http.Handler, error)` — the sea (pages handler) of vessel v, for its open v.Open.
- `Sea` — `type Sea struct{ Trunk string; Caps Caps; Cfg oar.Config; ... }` — the pages' handler: the trunk and the branches.
- `Sea.ServeHTTP` — `func (s *Sea) ServeHTTP(w http.ResponseWriter, r *http.Request)` — serves the pages.
- `Sea.Journeys` — `func (s *Sea) Journeys() int` — how many branches are alive.
- `Caps` — `type Caps struct{ MinGap time.Duration; Journeys, Daily int; ... }` — the limits (`FARDLUMA_*`).
- `CapsOf` — `func CapsOf(env func(string) string) Caps` — the caps from the environment (defaults for unset or wrong).
- `Footer` — `type Footer struct{ Text, URL, After string }` — the line at the foot of the pages: Text, a link to URL, then After.
- `FooterOf` — `func FooterOf(dir string) Footer` — the footer from the first open of kind pages in dir's vessel.toml.
- `Frames` — `func Frames(raw []string) [][]string` — caps the model's frames (count, lines, width) and pads them alike.
- `Lang` — `func Lang(header string) string` — the first language of an Accept-Language header, "en" when none.
- `TheEnd` — `func TheEnd(lang string) string` — "The End" in the browser's language, English when unknown.
- `Model` — `func Model(manifest, override string) string` — the model id of the journeys: override (`FARDLUMA_MODEL`), else the manifest's.
- `Trunk` — `func Trunk(purpose string) string` — the shared conversation: purpose and tone, then how to answer.
- `Reply` — `func Reply(answer string) page` — reads the model's JSON answer {text, ask, frames}, else the whole answer as text.
- `Keep` — `const Keep = 6` — how many of the last pages a branch keeps.

## Command `vessel` (cmd/vessel, internal/runner/app.go)

Commands (`vessel help` prints them): `run`, `run --turn <folder>`, `talk`, `listen`, `serve`,
`pack`, `live`, `revive`, `up`, `end`, `wash`, `say`, `install`, `install --skill`, `wake`, `spawn`,
`rest`, `append`, `follow`, `mirror`, `job`, `hear`, `help`. Exit: 0 done, 1 failed, 2 called wrong,
or a job's own code.

Flags: `run`/`talk`: `--model m`, `-v`, `--timeout d` (run), `--turn folder` (run), `--inbox dir`
(talk). `listen --since t`. `serve`: `--model m`, `--cert f`, `--key f`, `--addr a`. `pack`:
`--registry r`, `--repo r`, `--tag t`, `--out d`, `--runner d`. `say --as kind`. `spawn --parent p`.
`wake`: `--in d`, `--at hh:mm`, `--when-cmd c`, `--for child`, `--then text`, `--line id`, `--cancel id`,
`--list`. `append`: `--file f|-`, `--from name`, `--via channel`, `--key id`. `follow`: `--after id`,
`--last n`, `--by name`, `--talk`. `append` puts the captain's words into a vessel's inbox and voice.

A channel (the console, a page on a phone: [channels/phone](../channels/phone/README.md)) is a program
of its own that uses only these two: `append --via <channel> --key <id>` (the same key is taken once) and
`follow --talk` (the conversation with the captain as JSON lines). See FORMAT.md, "Channels".

`serve`: a `say` open answers `502` with the unsure `I could not answer just now.` when the model
call failed (most often no `ANTHROPIC_API_KEY` or oar login in serve's environment); the cause is
logged on stderr as `say: ...`. Set the key where serve runs and start it again.

## Environment variables read by the code

- `PORT` — serve's port (default 8080).
- `REGISTRY`, `REGISTRY_TOKEN` — pack's registry and its token.
- `VESSEL_NAME`, `VESSEL_SEA` — the vessel a turn's commands belong to, and the folder of its sea.
- `VESSEL_HARBOR` — a harbor's own folder, set by `up`/`live` of a vessel of kind harbor (with
  `VESSEL_SEA` = its `vessels` folder) when unset: a say or an ended child to `harbor` goes to its
  `run/inbox`, and a living vessel's said line (not its words) pokes its `run` folder, so the
  harbor hears the sea.
- `VESSEL_HOP` — set in a turn that heard lifted lines; `VESSEL_MAX_TOKENS` — a deckhand's max tokens.
- `OAR_SHELL` — the shell `wake --when-cmd` runs in; `NO_COLOR` — listen without color.
- `OAR_HOME` — the oar's folder (read through the oar): its login `auth.json` and settings
  `config.json`; unset: `oar` in the user config folder (`%APPDATA%`, `~/Library/Application Support`,
  `$XDG_CONFIG_HOME` or `~/.config`).
- An open's `token` names its bearer-token variable (e.g. `VESSEL_TOKEN`); model keys are the oar's.
- `FARDLUMA_*`, `LOOKOUT_*` — the examples' settings (their READMEs).
