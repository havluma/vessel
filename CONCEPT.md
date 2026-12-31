# The vessel

A vessel is a container with a purpose. It holds things: its words, its memory, its voice, its
tools, sometimes code of its own. The purpose says what belongs inside.

## What it is

A vessel is an agent that lives on between turns. It is one folder of plain text that says who
it is, what it remembers, what it may do and what it has said. A runner reads the folder and
brings it to life on a model through the oar (havluma/oar). The folder is the vessel; the process
that runs it is only a visit.

Why it exists: agents kept losing what mattered between turns (a wait hung unnoticed, a machine
woke not knowing time had passed). A folder of purpose, memory and voice, read fresh each turn,
and one typed line anyone can hear, are what stayed.

## The folder

```
vessel.toml   the manifest: name, kind, purpose, needs, content, allowed, open
PURPOSE.md    its own words: who it is, how it works, what it never does
memory.md     what it keeps between turns (it rewrites this through the runner)
voice.log     what it has said, append-only, one message per line
```

Anything else is optional: scripts, a log another program writes for it, a program of its own.
The format is in [FORMAT.md](FORMAT.md).

## Purpose

Every vessel has one purpose: one sentence in the manifest, and in its own words in
`PURPOSE.md`. The runner puts it first, before anything else the model sees. A vessel with no
purpose is not valid. A purpose may be a chore that ends, a watch that never does, or company.

## Memory

A model forgets everything between calls, so continuity lives in files. `memory.md` is a short,
dated notebook: the vessel asks to remember, the runner writes it, and it is read back each turn
with the last lines of its voice. So every turn can be a fresh session, and a crash or a new
machine loses nothing that mattered. A vessel that should remember nothing says so
(`write = []`).

## In and out: three directions

Everything that passes the vessel's wall goes one of three ways.

- **Open**: the outside reaches the vessel and gets an answer. A message to `say`, a visitor's
  page, a request to a gateway. Each open is declared in the manifest as `[open.<name>]`.
- **Voice**: what the vessel says unasked. Each line in `voice.log` is a time and a typed
  message: a head line with the kind, who says it and what it is about, then the text. Kinds
  include `need` (something must be done, and by whom), `ask`, `learned`, `made`, `tell` and
  `ripple`. The file is only appended to, so anyone can tail it or pick up where they stopped.
- **Acts**: the vessel reaching the world: reading, writing, calling, running a command. What it
  may reach is in `[allowed]`: files, commands, network, `acts`.

A vessel with no opens still lives (rounds, memory, voice), but nothing outside can call it.

## Opens

An open has a name, a **kind**, who may enter, a path, and optional limits:

```toml
[open.journey]
kind   = "pages"
public = true          # or token = "<ENV VAR>": exactly one of the two
path   = "/"           # a prefix; default /<name>
limits = { size = "4k", rate = "60/min", time = "90s" }
```

- **The kind is the form**: a name that points to code. `say` is built in: a message in, the
  reply out, one at a time. A vessel's own program registers other kinds (pages for people, an
  OpenAI-compatible gateway) and then starts the same frame. A kind with no code stops the start.
- **Who may enter**: anyone (`public`), or whoever holds the bearer token in the named
  environment variable (compared as a hash; the manifest never holds the value).
- **The path is a prefix.** The open owns everything below it; the longest prefix wins. No
  wildcards. A path nobody owns gives 404. `/healthz` belongs to the host and is always open.
- **Limits answer calmly**, in the open's own form (an `unsure` message, a quiet page), never as a
  crash or a bare 500.
- **Records are metadata only** by default: time, open, outcome, size, duration. Not what was
  written, not what was answered.

## Who controls what

Control comes in layers. Each says one thing; none needs the others to be honest.

1. **The purpose**: why the vessel exists. It decides what it does and what it returns.
2. **The manifest**: declares all its IO: `[open.<name>]`, the voice, `[allowed]` with `acts`.
   What is not declared is not open and not allowed.
3. **The runner and its frame**: open only what is declared, and enforce the manifest.
4. **Guards**: code the builder chooses. They stand in two places: at an open (the frame: who
   may enter, the limits, the declared path) and at an act (between the model and the world,
   checked against `[allowed]`: the runner offers only the tools of allowed acts). Ours are what you get by default.
5. **The host**: the real wall. Network, ports, secrets, TLS. A declaration is not a sandbox:
   code can step around it, the host's network cannot be.

The concept is neutral. It says where IO is declared and who enforces it, never what is allowed.
Rules about what a vessel should not do are guards a builder chooses with its purpose. From
outside, the model follows its provider's rules, and the host and the law apply.

## Run, talk, listen, serve, pack

One command reaches every vessel: **run** (one round), **talk** (a chat), **listen** (its voice),
**serve** (its opens over HTTP) and **pack** (folder plus runner as one container image). The
vessel command serves the built-in kinds. A vessel whose opens need code of their own, or that
has work beside them, brings its own program: a `main` package that registers its kinds (package
`open`) and calls the frame. Fardluma registers its pages; the lookout runs a watcher beside
`say`. `pack` builds that program as the image's runner.

## Many calls at once

A vessel may be asked many things at once. The rule is **share the start, not the state**: what
every call needs is fixed and shared; what one call adds is its own until deliberately merged.

1. **Many strangers, one start: trunk and branches** (fardluma). Every visitor gets a branch of
   one fixed, cached trunk. A branch keeps only its last few turns, in memory, and is dropped
   when idle.
2. **One being, one open: a fresh session per message** (lookout). `say` takes one message at a
   time because the vessel has one memory, and two writers would race.
3. **One being, many threads: fork, act in turn, fold back** (an orchestrating vessel). A new
   message during a turn starts a branch from the conversation as it was. Looking runs freely;
   changing takes one shared lock. Each branch folds back, whole and in order: one voice.

## The examples, as evidence

- **lookout** (keeper, in the cloud): stays awake while its owner's machines sleep. A watcher
  writes a log; the vessel reads it and answers through `say`. Lesson: separate the program that
  notices from the being that speaks.
- **fardluma** (public pages): journeys as trunk and branches, no memory at all, its own program
  for its pages. Lesson: the thinking blocks must go when a branch's history is cut.
- **utter** (companion, small local model): talks, remembers a little, runs nothing. Lesson: a
  vessel does not need a chore or a big model.
- **wick** (keeper on the machine itself): read-only rounds, dated measurements in memory.
  Lesson: a narrow allowed list plus one gathering script makes a cheap, safe round.

## Using it in your own tool

- **A vessel is just the folder.** The manifest is plain TOML, so your tool can make, read and
  change vessels directly. It is enforced only where a runner enforces it.
- **The runner is replaceable.** Use the library pieces (the manifest, tools and intro, voice,
  the open frame), or write a runner that honours the same files.
- **Your tool decides when it lives.** A timer wakes it for a round, a person for a chat, a
  request through an open.
- **Listening is reading a file.** Tail voice.log from a byte offset. The message shape is the
  carrier's `msg` package, readable from any language.
- **Secrets stay outside.** The manifest names environment variables, never values.
- **Carrying it.** `pack` gives a standard OCI image. State in memory: run one replica. State in
  files: give it a disk, or accept a fresh start from the image.

## What a vessel is not

Not a process or a container (a container is one way to carry it), not the engine (the oar
thinks within a turn, the vessel holds what lasts between turns), not a general web server (it
serves only its declared opens), and not a template: the examples are evidence, not forms.

## Principles

1. **The folder is the being.** If the folder exists, the vessel exists, on any machine.
2. **Purpose first.** One sentence says why it exists, and everything follows from it.
3. **Readable by a person.** Plain text you can study and diff; its history is in git.
4. **Memory in files, so every turn can be fresh.** Continuity never depends on a process.
5. **Declared IO.** Opens, voice and acts are in the manifest. What is not written is closed,
   and a declaration that cannot be kept stops the start.
6. **Share the start, not the state.** Many calls branch from a fixed start; only acts on a
   shared world take turns; branches fold back so the vessel speaks as one.
7. **Speak in one typed line.** Every message has a kind, a speaker and a subject.
8. **Felt time.** A vessel does not feel time pass, so every turn is told the time, every wait
   has a deadline, and whoever wakes it says how long it slept.
9. **Walls by consequence, not by place.** What can be undone may be tried freely; what cannot
   (a push, a payment, a message to a person, production data) goes through a named gate.
10. **Portable by nature.** A folder or a packed container that runs anywhere; it says itself
    what it needs (model, opens, needs). Moving a whole home of vessels is the host's job.
