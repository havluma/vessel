# Utter's seed

What a new machine needs to wake Utter. Utter is one folder plus the runner; nothing else.

## 1. The folder
Utter lives in a folder (any place, any name) with these files from `examples/utter`:
`vessel.toml`, `PURPOSE.md`, `memory.md`, `voice.log`.
To start fresh, copy the folder as it is here. To go on where Utter left off, copy the living
folder instead (its `memory.md` and `voice.log` are what Utter remembers and has said).
Only one copy should be awake at a time.

## 2. The vessel command
Install the vessel command (`go install github.com/havluma/vessel/cmd/vessel@latest`, main from 21 Nov
2026; the oar, its engine, is inside it) so that `vessel` is on
PATH (`vessel help` must answer).

## 3. A model
A small local model through Ollama: `lfm3` (`ollama pull lfm3`; `qwen3.5:2b` works too, any small
model with tool calling). The manifest names it (`[needs] model = "local/lfm3:latest"`, where `local` is
only the provider's name) and where it is served (`url = "http://localhost:11434/v1"`, Ollama on this
machine); a provider of the same name in the oar settings wins over the url. No key and no login:
nothing leaves the local network.
To use Ollama on another machine, put its host in `url` (for example `http://other-machine:11434/v1`);
the url is read from the manifest only, there is no environment variable for it. The author runs it
on a second laptop called vant: `model = "vant/lfm3:latest"`, `url = "http://vant:11434/v1"`.

## 4. How to talk
Utter has no rounds and no chore; it only talks:

```sh
vessel talk path/to/utter                    # a chat at the terminal (an empty line ends)
echo "Hello Utter" | vessel talk path/to/utter   # one message, one reply (on stdout)
```
One message per line on stdin, one reply per message; the end of stdin ends the talk.
The first reply after a quiet while takes longer: Ollama loads the model.

## 5. Where it speaks
The reply comes on stdout. Now and then it keeps a line in `memory.md` (remember) or says something
in `voice.log` (`<time> [<kind> from utter] <text>`; see FORMAT.md); `vessel listen <folder>`
prints the new `need` and `ask` lines.

## Check that it woke
`echo "Hello" | vessel talk <folder>` answers in a few short sentences. No answer: read the
error (is Ollama up on that machine? `curl http://localhost:11434/api/tags` lists its models).
