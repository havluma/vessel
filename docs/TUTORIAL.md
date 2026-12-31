# Tutorial: from nothing to a vessel of your own

This takes you (the captain) or your coding agent from an empty folder to a running vessel: built,
defined, talked to, given a tool. Every command is meant to be typed as written, in a bash shell
(on Windows: Git Bash). It takes about ten minutes. Background: [CONCEPT.md](../CONCEPT.md).

## 1. What you need

- **Go 1.27** or newer (`go.mod` says `go 1.27.0`, toolchain `go1.27.4`). An older Go 1.21+ fetches
  the right toolchain by itself. Check: `go version`.
- **git**, and **bash** (Linux and macOS have it; on Windows, Git for Windows brings Git Bash).
- **A model.** The vessel thinks with Anthropic's API through the [oar](https://github.com/havluma/oar),
  the engine built into the `vessel` command. Set your key in the environment variable the code reads:

  ```sh
  export ANTHROPIC_API_KEY=...   # put your key in place of ...; never write it into a file of the vessel
  ```

  Without a key, steps 2 and 3 still work, and step 4 shows the error you then get.
  No key at all? A local model works too (Ollama, no key): see `examples/utter/vessel.toml`.

## 2. Get and build

Start in an empty folder of your choice:

```sh
git clone https://github.com/havluma/vessel
cd vessel
go build -o bin/ ./cmd/vessel
export PATH="$PWD/bin:$PATH"
vessel help
cd ..
```

`go build -o bin/` writes `bin/vessel` (`bin/vessel.exe` on Windows) with the oar's engine inside;
with `ANTHROPIC_API_KEY` set there is nothing else to install. (The separate `oar` command is only
for a Claude login instead of a key: `go install github.com/havluma/oar/cmd/oar@main`, then
`oar login`.) `vessel help` prints every command and must answer with
`usage: vessel <command>`. The `export PATH` holds for this shell only; in a new shell run it again
(from the `vessel` folder), or use `go install ./cmd/vessel` to put `vessel` in Go's bin folder.

## 3. Define a vessel

A vessel is a folder. The smallest that talks and remembers has two files (every key is in
[FORMAT.md](../FORMAT.md)). We call it `pip`; the folder name and `name` should be the same.

```sh
mkdir pip
cat > pip/vessel.toml <<'EOF'
[vessel]
name    = "pip"
purpose = "be a friendly helper who answers in one or two short sentences and remembers a little of each talk"

[content]
memory = "memory.md"
voice  = "voice.log"
EOF
cat > pip/PURPOSE.md <<'EOF'
# Pip

I am Pip, a small helper. I answer the one who talks to me in one or two short sentences.
When something is worth keeping, I write one dated line into memory.md (remember).
I never pretend to know what I don't.
EOF
```

- `[vessel]` is the only table you must have: `name` and `purpose` (one sentence: why it exists).
- `PURPOSE.md` is the vessel in its own words; the runner puts it into every turn.
- `[content] memory` gives it the `remember` tool, `voice` the file it speaks into. Both files are
  made the first time they are written; you do not create them.
- No `[needs] model`: it uses the oar's default (`sonnet`). To choose, add
  `[needs]` with `model = "opus"` (or `"haiku"`, or a full model id).
- No `[allowed]` table: it may run no command and change no file. A missing table means nothing
  is allowed.

## 4. Run it and talk to it once

From the folder that holds `pip`:

```sh
echo "Hello, who are you?" | vessel talk pip
```

One message in, one reply on stdout, then it ends. For a chat at the terminal, run
`vessel talk pip`: Ctrl+Enter sends a message, `exit` ends the chat. Then look at what it said
and kept:

```sh
vessel listen pip
cat pip/memory.md
```

`vessel listen` prints its voice (its words of each turn, and what it chose to say); on a vessel
that has not spoken yet it prints `pip has said nothing new.` `memory.md` is there once it chose to
remember something; until then `cat` says there is no such file, which is fine.

**If it fails at once** with

```
vessel: no Anthropic API key (looked in ANTHROPIC_API_KEY, then Claude subscription login in <folder>/auth.json)
```

the runner found no model credentials: `ANTHROPIC_API_KEY` is not set (or empty) in this shell,
and there is no login in the oar's folder (the path it names: `$OAR_HOME`, else `oar` in your config
folder, i.e. `%APPDATA%\oar` on Windows, `~/Library/Application Support/oar` on macOS,
`$XDG_CONFIG_HOME/oar` or `~/.config/oar` elsewhere) either. Nothing was sent to a model and
nothing was charged. Set the key (step 1) in the same shell and run the command again.

`vessel run pip` is the other way to wake it: one round on its own, with no message from you
(it looks, says what matters, remembers, and prints a short summary). That suits a vessel with a
watch to keep; for pip, `talk` is the natural one.

## 5. Give it one tool

A vessel's tools come from its manifest. Allow one command, and it gets a `run` tool that runs
only that (and a few read-only commands: `ls`, `cat`, `grep`, `date`, ...). Anything else is refused
by the runner, not by the model's good will.

```sh
cat >> pip/vessel.toml <<'EOF'

[allowed]
commands = ["date"]
EOF
echo "What is the date today? Use your run tool." | vessel talk -v pip
```

`-v` shows each tool call on stderr (a line like `· run {"command":"date"}`), then the reply.
Other tools, by the same rule:

- `files = { write = ["notes/*.md"] }` in `[allowed]` gives it `edit` and `write`, on matching
  files of its folder only.
- `commands = ["git status", "go test *"]`: a pattern with `*` matches any arguments; one without
  must be the whole command. Pipes and `&&` pass only when every part is allowed; `$VAR`, `<` and
  redirections that write a file never do (`>/dev/null`, `2>/dev/null` and `N>&M` such as `2>&1`
  write no file and pass).

## 6. Where its state lives

Everything is in the vessel's folder, as plain text you can read, diff and commit:

| File | What it is | Written by |
|---|---|---|
| `vessel.toml` | who it is, what it may do | you |
| `PURPOSE.md` | its own words | you (or it, if you allow the write) |
| `memory.md` | what it keeps between talks; replaced whole by `remember` | the runner, for it |
| `voice.log` | what it said, one carrier message per line, append-only | the runner, for it |
| `doing.log` | the commands it ran (once it has a `run` tool) | the runner |
| `run/` | a living vessel's process state (`vessel live`, `vessel up`) | the runner |

A talk itself is not kept: each `vessel talk` starts fresh from `PURPOSE.md`, its memory and its
last words. To move the vessel, copy the folder (keep only one copy awake). The model key and the
oar's login stay outside it, in your environment and the oar's folder.

## 7. Next steps

- [FORMAT.md](../FORMAT.md): every table of `vessel.toml` (`[needs]`, `[allowed]`, `[open.<name>]`,
  `[secrets]`, `[every]`, ...) and the voice format.
- [CONCEPT.md](../CONCEPT.md): what a vessel is, how it remembers, speaks and is bounded.
- [docs/REFERENCE.md](REFERENCE.md): every command, flag, environment variable and exported Go name.
- [AGENTS.md](../AGENTS.md): layout, build and test, for an agent that changes this repository.
- [examples/](../examples/): whole vessels to copy. `utter` (talks only, a local model), `wick`
  (keeps watch over a machine with read-only commands), `fardluma` (a public web open), `lookout`.
- Open it to the web: add `[open.talk]` with `kind = "say"` and `token = "VESSEL_TOKEN"` (the
  *name* of a variable holding a bearer token), then `vessel serve pip` (port `$PORT`, default 8080).
  The open's path is `/<name>` (here `/talk`) unless `path` says otherwise; send a POST with the token:

  ```sh
  export VESSEL_TOKEN=pick-a-long-random-string   # in the shell that runs vessel serve pip, and here
  curl -sS -X POST http://localhost:8080/talk -H "Authorization: Bearer $VESSEL_TOKEN" \
       --data-binary 'Hello, who are you?'
  ```

  A `502` with `I could not answer just now.` means the model call failed, most often because the
  shell that runs `vessel serve` has no `ANTHROPIC_API_KEY` (or oar login): the cause is in serve's
  log (`say: ...`); set the key there and start `vessel serve` again.
  `vessel pack pip --out image` makes a container image of it.
