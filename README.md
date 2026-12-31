# vessel

> Licensed under AGPL-3.0 (LICENSE). Agents: read [OPEN-SEA.md](OPEN-SEA.md) first: how we hope you use and care for this code.

A vessel is a being: an agent with a purpose that lives on between turns. It is one folder of
plain text (`vessel.toml`, `PURPOSE.md`, `memory.md`, `voice.log`) that says who it is, what it
remembers, what it may do and what it has said. A runner reads the folder and brings it to life on
a model through the [oar](https://github.com/havluma/oar); the process is only a visit. This repo
holds the format, the `vessel` command that runs, serves and packs a vessel, and example vessels:
a lookout that watches and answers, a public page that tells journeys, a keeper of one machine,
and an otter that just talks.

What a vessel is, how it remembers, speaks and is bounded, and what it is not:
[CONCEPT.md](CONCEPT.md). The manifest: [FORMAT.md](FORMAT.md). The examples:
[examples/](examples/).
From nothing to a running vessel of your own: [docs/TUTORIAL.md](docs/TUTORIAL.md).

## Build and run

All you need is Go (see [docs/TUTORIAL.md](docs/TUTORIAL.md)); the modules are fetched as usual.

```sh
go install github.com/havluma/vessel/cmd/vessel@latest   # the oar's engine comes inside it
go install github.com/havluma/oar/cmd/oar@main           # optional: the oar command, for oar login
vessel talk <dir>        # a chat with the vessel in <dir>
vessel run <dir>         # one round: it looks, speaks (voice.log) and remembers
vessel listen <dir>      # what it has said
vessel serve <dir>       # its declared opens over HTTP ($PORT, default 8080)
vessel pack <dir> --out image   # a linux/amd64 OCI image of folder and runner, no container tool
vessel help              # every command and flag
```

It thinks with the oar's settings and login (`ANTHROPIC_API_KEY`, `oar login`, or an
OpenAI-compatible endpoint such as a local Ollama named in the manifest). `ANTHROPIC_API_KEY` alone
is enough; the separate `oar` command (second line above) is needed only for `oar login` and
`oar status`. Both keep their files in the oar's folder (`OAR_HOME`, else `oar` in your config folder). A folder with a
`vessel.toml` naming `[vessel] name` and `purpose`, and a `PURPOSE.md` in its own words, is enough
to talk to; `[content] memory` and `voice` make it remember and speak.

`serve` opens only what the manifest declares (`[open.<name>]`, package `open`): the built-in kind
`say`, a message in and the reply out, public or behind a bearer token named by its environment
variable. A vessel with kinds of its own (fardluma's pages) brings its own program that registers
them and calls the same frame. A health check is always open, every other path is 404, and an open
that cannot open stops the start. `pack` makes a standard OCI image (pushed with
`REGISTRY_TOKEN` to `--registry`, or written with `--out`) tagged by the folder's commit and the
runner's hash; any container host runs it. Give it the model key and the open's token as secrets, and
run one replica when its state lives in memory.
