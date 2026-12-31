# Wick's seed

What a new machine needs to wake Wick. Wick is one folder plus the runner; nothing else.

## 1. The folder
Wick lives in a folder (any place, any name) with these files from `examples/wick`:
`vessel.toml`, `PURPOSE.md`, `memory.md`, `voice.log`, `look.sh` (the one look: all the numbers in one call) and the boot scripts `boot.sh`, `boot.ps1`. `look.sh` needs bash (on Windows Git Bash, which the oar uses anyway).
To start fresh, copy the folder as it is here. To go on where Wick left off, copy the living
folder instead (its `memory.md` and `voice.log` are what Wick remembers and has said).
Only one copy should be awake at a time: memory and voice are not merged between machines.

## 2. The vessel command
Install the vessel command (`go install github.com/havluma/vessel/cmd/vessel@latest`, main from 21 Nov
2026; the oar, its engine, is inside it) so that `vessel` is on PATH
(`vessel help` must answer). Wick also looks at `go` and `npm` if the machine has them; a missing
one is no failure.

## 3. A model login
`oar login`, or `ANTHROPIC_API_KEY` in the environment of whoever starts Wick. The key is never
put in the folder.

## 4. How a round is started
One round = look, say, remember, then stop:

```sh
sh boot.sh [folder]                      # Linux (and macOS)
powershell -ExecutionPolicy Bypass -File boot.ps1 [folder]       # Windows
```
Both run `vessel run <folder>`; the folder defaults to the one the script is in. Wick runs only
when started, so put the command in cron or a systemd timer (e.g. hourly) to keep it awake.
A round never waits for input. It takes about a minute (it was 15-20 minutes on Windows when Wick ran
`du` on the big Go and npm caches; `look.sh` now measures them in seconds with robocopy /L), and nothing is written to `voice.log` until near the end.
Each command it runs is shown on stderr as it goes, so a slow round is seen working. A round that
passes its time limit (45 minutes; `vessel run --timeout 1h <folder>` for more) stops with a
clear error. `vessel talk <folder>` is a chat.

## 5. Where it speaks
`voice.log` in the folder, append-only, one carrier message per line
(`<time> [<kind> from wick] <text>`; kinds need, ask, learned, made; see FORMAT.md).
`tail -f voice.log`, or `vessel listen <folder>` for the new `need` and `ask` lines.
`memory.md` in the same folder is what it keeps between rounds.

## Check that it woke
After a round `voice.log` has new lines with today's time and `memory.md` has a new dated
measurement. No new lines: read the error the round ended with (stderr, exit code not 0).
