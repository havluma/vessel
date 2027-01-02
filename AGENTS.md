# AGENTS.md

Guide for a coding agent that uses or changes this repository. Read [OPEN-SEA.md](OPEN-SEA.md)
first. The full exported API and the `vessel` command are in [docs/REFERENCE.md](docs/REFERENCE.md).
From nothing to a running vessel of your own, step by step: [docs/TUTORIAL.md](docs/TUTORIAL.md).

## What it is

vessel (module `github.com/havluma/vessel`) is an agent with a purpose kept as one folder of plain text
(`vessel.toml`, `PURPOSE.md`, `memory.md`, `voice.log`). The `vessel` command reads that folder and runs
its turns on the oar (`github.com/havluma/oar`: model calls, tools, guard), then serves and packs it.
Background: [CONCEPT.md](CONCEPT.md). The manifest format: [FORMAT.md](FORMAT.md).

## Layout

| Path | Role |
|---|---|
| `vessel.go` | package doc, `Manifest`, `Read` (vessel.toml), `Say`/`SayAt` (voice.log), models |
| `runner.go`, `shell.go` | what a runner gives the agent: `Tools`, `Intro`, `CommandAllowed`, `Writable`; command splitting |
| `turn.go` | the turn folder (`turn.json`, `add.jsonl`, `events.jsonl`, `result.json`, `stop`) |
| `sea.go`, `listen.go`, `waits.go` | reading siblings' voices (`ReadSea`, `Cursor`), ears (`[listen]`), waits (`run/waits.json`) |
| `open/` | package `open`: the HTTP frame for `[open.<name>]`, built-in kinds `say` and `voice`, `Register` |
| `pack/` | package `pack`: a linux/amd64 OCI image without docker, pushed or written as a layout |
| `cmd/vessel/` | `main` of the `vessel` command: dispatches to `internal/runner` |
| `internal/runner/` | the command itself: `app.go` (`Usage`, `Run`, the switch), one `vessel_<topic>.go` per command or topic, platform files `*_unix.go` / `*_windows.go` / `killjob_other.go` |
| `channels/` | channels to a vessel, programs of their own that use only `vessel append` and `vessel follow --talk`: `phone/` (a chat page) |
| `examples/` | example vessels: `fardluma/` (own program and open kind `pages`), `lookout/` (own Go module), `wick/`, `utter/` |
| `.github/workflows/ci.yml` | CI |

## Build, vet, test (as CI runs them)

Workflow `.github/workflows/ci.yml`, job `test`, on `ubuntu-latest` and `windows-latest`, Go from
`go.mod` (`go 1.27.0`, toolchain `go1.27.4`):

```sh
go vet ./...
go test ./...
cd examples/lookout && go vet ./...     # step "go vet (examples/lookout)"
cd examples/lookout && go test ./...    # step "go test (examples/lookout)"
go test -race ./...                     # Linux only (step "race detector (Linux)")
```

oar and carrier are public modules, so a plain `go mod download` fetches them; no extra access is
needed.

Build the command: `go build ./cmd/vessel` (or `go run ./cmd/vessel help`).

## Quick-test habit

Run a fast test of what you changed; leave the long suites to CI:

```sh
go test . -run TestNameOfYourTest              # root package
go test ./internal/runner -run TestX           # the command (the full package takes about a minute)
go test ./open ./pack                          # seconds
go vet ./...
```

`gofmt -l <file>` must print nothing for each Go file you touch. The race run, the second OS and
`examples/lookout` (a separate module) are CI's job unless you changed them.

## Conventions seen in the code

- Doc comments on every exported name, in short plain sentences; the package doc of the root is in
  `vessel.go`, of `open` in `open/open.go`, of `pack` in `pack/pack.go`.
- Errors: wrapped with `fmt.Errorf("%w: ...")`, checked with `errors.Is`/`errors.As`. A command-line
  mistake is `runner.ErrUsage` (exit 2); `runner.ExitCode` carries a job's own exit code; others exit 1.
- Code that reads the environment takes `env func(string) string` (the runner's `app.env`,
  `open.Frame.Env`, `fardluma.CapsOf`), nil meaning `os.Getenv`, so tests pass their own.
- Tests sit beside the code in the same package, one `_test.go` per topic
  (`internal/runner/vessel_<topic>_test.go`). The model is faked (`fakeModel` in
  `internal/runner/helpers_test.go`), registries and HTTP with `httptest`, folders in `t.TempDir()`.
- Platform code: `//go:build !windows` / `//go:build windows` pairs defining the same unexported
  functions (`alive`, `detach`, `watchDir`, `killTreeOnExit`).
- Files written whole are never left half (`WriteResult`); voice files are append-only, one carrier
  message line each, capped at `VoiceMax` bytes.
- A missing manifest table means nothing allowed: new rules fail closed.

## How a vessel is defined

A folder with `vessel.toml` (`[vessel] name` and `purpose` at least) and `PURPOSE.md`; or only
`PURPOSE.md`. Every table is in [FORMAT.md](FORMAT.md); `Manifest` in `vessel.go` is what the
runner reads of it, and `open.Read` (`open/open.go`) reads `[open.<name>]`. Small real ones:
`examples/utter/vessel.toml` (talk only, local model), `examples/wick/vessel.toml` (allowed
commands), `examples/fardluma/vessel.toml` (a public open).

## How to add ...

- **A manifest key**: a field in `Manifest` and its line in `Read` (`vessel.go`, the `vals["table.key"]`
  map), its section in `FORMAT.md`, a test in `vessel_test.go`.
- **A tool of every vessel**: `Tools` in `runner.go` (pattern: `say`, `remember`); guard paths with
  `Writable` and commands with `CommandAllowed`. Tools of a whole-conversation turn come as
  `TurnTool` (`turn.go`) and become oar tools in `commandTools` (`internal/runner/vessel_turn.go`);
  a deckhand's `chore` and `say` are in `deckhandTools` (`internal/runner/vessel_deckhand.go`).
- **An open kind**: a `open.Kind` (`New`, optional `Limited`), registered with `open.Register` by
  the vessel's own program before the frame starts; see `examples/fardluma/cmd/fardluma/main.go`
  and `examples/fardluma/fardluma.go`. Built-in kinds live in `open/say.go` and `open/voice.go`.
- **A command or flag**: the case list in `cmd/vessel/main.go`, `Usage`, `Commands` and the
  `app.run` switch in `internal/runner/app.go`, the code in a `internal/runner/vessel_<topic>.go`
  with flags via `a.flags(name)`; a test in `cmd/vessel/main_test.go` or the topic's `_test.go`.

## Keys and secrets

- Never write keys, tokens or credentials into files, tests, docs or a `vessel.toml`: the manifest
  names secrets and environment variables, never values (`[secrets]`, `[open.<name>] token`,
  `[[mcp]] headers`). Tests use fake values.
- Model keys and login are the oar's (`ANTHROPIC_API_KEY`, `oar login`; see the oar's AGENTS.md).
  `ANTHROPIC_API_KEY` alone is enough. The `vessel` command does not install an `oar` command; for
  `oar login` install it with `go install github.com/havluma/oar/cmd/oar@main`.
- Variables the code here reads: `PORT` (serve), `REGISTRY`, `REGISTRY_TOKEN` (pack),
  `VESSEL_NAME`, `VESSEL_SEA`, `VESSEL_HOP`, `VESSEL_MAX_TOKENS` (between vessels and their turns),
  `VESSEL_HARBOR` (a harbor's own folder, set for kind harbor; `internal/runner/vessel_say.go`),
  `OAR_SHELL` (the shell of `wake --when-cmd`), `OAR_HOME` (the oar's folder with its login
  `auth.json` and settings `config.json`; unset: `oar` in the user config folder, read through the
  oar), `NO_COLOR` (listen), the token variable an open
  names (e.g. `VESSEL_TOKEN`), and in examples `FARDLUMA_*` and `LOOKOUT_*` (see their READMEs).

## Do not

- Commit secrets, `.env` files, `run/` folders of a living vessel, or a sealed file's key.
- Weaken `CommandAllowed`, `Writable`, the open guard (`open/frame.go`) or the say rules without a
  test that shows the new rule.
- Import `internal/runner` from outside this module, or document it as API (it may change).
- Change a voice line's shape: it is the carrier message format other readers share.
