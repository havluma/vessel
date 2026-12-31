# Wick

The first standalone vessel: a small keeper that watches the health of the machine it lives on
(free disk, the Go build cache, the npm cache, load), says plainly what is needed, and remembers
between runs. It only looks; it never deletes anything. See [PURPOSE.md](PURPOSE.md) and the
manifest [vessel.toml](vessel.toml).

## Run it
You need the vessel command (`go install github.com/havluma/vessel/cmd/vessel@latest`) and a model login (`oar login`, or `ANTHROPIC_API_KEY`).

```sh
vessel run  path/to/wick      # one round: look, say, remember
vessel talk path/to/wick      # a chat with it (an empty line ends), same limits
vessel run -v path/to/wick    # also show each command it runs, on stderr
```
Run it on a copy if you want to keep this folder clean: its memory and voice change as it works.

## What is in the folder
| file | what |
|---|---|
| `vessel.toml` | the manifest: purpose, needs, content, allowed |
| `PURPOSE.md` | who it is and how it works |
| `look.sh` | the one look: disks, load, Go and npm cache sizes in one call (read-only) |
| `memory.md` | what it keeps between runs; the runner rewrites it when the vessel asks to remember |
| `voice.log` | what it says, append-only, one message per line: `<time> [<kind> from wick] <text>` (kind: need, ask, learned, made; see FORMAT.md) |

## Listen to it
`voice.log` is the stream: one line per thing said. `tail -f voice.log`, or let another worker
read the `need` and `ask` lines and act on them (`vessel listen path/to/wick` prints the new ones).

## How it is held to its limits
The runner gives it `read`, `grep` and `glob` inside this folder, a `run` tool that refuses any
command not listed in `[allowed] commands` (and any redirection, substitution or line break), and
`say` and `remember`, which are the only things that write. It cannot change `vessel.toml`.
