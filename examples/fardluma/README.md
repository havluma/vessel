# fardluma

A public page where anyone names their vessel and sails a short, unknown journey, one quiet page
at a time (12 pages by default). Nobody knows where it goes: a small model writes each page as the sailor goes, and now
and then asks where to steer.

*Fardluma* is a made-up word: a journey (Swedish *färd*) and the half-light it goes through.

## What it is

- A vessel folder (`vessel.toml`, `PURPOSE.md`) with its own program, `cmd/fardluma`: it registers
  the open kind `pages` (this package) and serves the folder like `vessel serve`. Its one open is
  `[open.journey]`: kind `pages`, public, at `/` (it owns every path below). `GET /healthz` belongs
  to the host; nothing else is open.
- The page is a fixed frame drawn by the vessel (plain HTML and CSS, no script): the text in the
  middle, one input with only a bottom border when the page asks something, else a quiet
  "continue"; a footer from `[open.journey]` in `vessel.toml`, if any. The first page asks *What is your
  vessel name?*
- The journey ends: it has `FARDLUMA_PAGES` pages (12). Each message tells the model "page k of
  N", so the story builds, turns toward home near the end and closes on the last page. That page
  has its closing text and frames, then *The End* (in the visitor's language, English when it is
  not known) and a button *Start a new journey* (only a bottom border) that drops the journey and
  goes back to the vessel-name page.
- Between pages a loader, still no script: a submit is a POST that redirects to `/`, and that GET
  streams. At once (flushed) it sends the head and a waiting block: the previous page's frames
  still moving (the calm sea on the first), its text fading out fully in 0.7 s (or a soft …). Then
  it asks the model and writes the new page into the same response, in the same grid cell as the
  waiting block, so nothing jumps: the waiting block fades out once the new page is there
  (`body:has(.new) .wait`) and the new one fades in after it (an animation delay of 0.7 s). If the
  model fails, the calm *the sea is quiet* text comes instead. Reduced motion: no fades, no moving
  frames. A reload while a page is written waits for that same page. `FARDLUMA_MODEL=fake` takes
  2 s (`FARDLUMA_FAKE_SECONDS`), to see it.
- The words come from the newest Haiku model the oar knows (`model = "anthropic:haiku"`, now claude-haiku-5-5). The model
  only answers `{"text": "...", "ask": true|false}`; the frame shows the text escaped. It never
  writes HTML.
- One trunk, many branches: `PURPOSE.md` (its purpose and tone) is the same for everyone; each visitor
  is a branch of it (the oar's branching), holding only its last 6 pages, so a long journey costs as little as a short one.
  The pages are in the visitor's browser language (Accept-Language), English when unsure.
- Nothing is kept: branches live in memory (a cookie names yours) and are gone after 30 minutes
  idle or a restart. What visitors write is never stored or logged.

## Limits

Set by environment variables; over one, the visitor gets a calm page (*the sea rests*).

| variable | default | |
|---|---|---|
| `FARDLUMA_MIN_SECONDS` | 2 | seconds from one page finished to the visitor's next submit (a sooner one waits) |
| `FARDLUMA_MAX_JOURNEYS` | 50 | journeys at once |
| `FARDLUMA_DAILY_PAGES` | 2000 | pages a day for everyone (UTC days) |
| `FARDLUMA_IDLE_MINUTES` | 30 | a journey idle this long is dropped |
| `FARDLUMA_PAGES` | 12 | pages of a journey; the last one ends it |
| `FARDLUMA_MODEL` | | another model id; `fake` writes stand-in pages without any model |

## Run it locally

From the root of this repository (Go 1.26):

```sh
FARDLUMA_MODEL=fake go run ./examples/fardluma/cmd/fardluma serve examples/fardluma    # no model, no key
go run ./examples/fardluma/cmd/fardluma serve examples/fardluma                        # with the model
```

then open http://localhost:8080 (`--addr :9000` or `PORT` for another port). With the model it uses
the oar's settings and login (`oar login`), else an Anthropic API key in `ANTHROPIC_API_KEY`.

## Carrying it

`vessel pack examples/fardluma --runner examples/fardluma/cmd/fardluma` (from the repo's root)
makes an OCI image of this folder and its own program; any container host runs it. A public page runs on
an API key, never on a personal login: give `ANTHROPIC_API_KEY` as a secret of the host. Run one
replica: the journeys live in its memory. The limits are environment variables (`FARDLUMA_*`), and
the footer is in the `[open.journey]` table of `vessel.toml`.
