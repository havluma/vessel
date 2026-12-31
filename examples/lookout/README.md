# Lookout

*Purpose: an always-on example vessel that watches a production system read-only and answers "what happened tonight?". Any HTTP client with the bearer token can ask it.*

A vessel in a container is a small worker with one purpose and its own folder and memory, with the
oar (the agent) inside it, in a container that stays awake while its owner's laptops sleep. This one
watches one production system: its Log Analytics workspace and the URLs that
must answer, keeps a short log of what is NEW, and answers when spoken to ("what happened tonight?").

```
a caller   ──HTTPS POST /say, bearer token──▶  a container (1 replica, always on)
                                                 lookout: ONE Go binary
                                                  ├─ watcher: Log Analytics + URLs, read-only, every hour → watch.log
                                                  └─ listener: message → the oar (a library, in-process) → reply
```

- Its own program is only the watcher (`watch.go`, `watchlog.go`) and a small `main.go`: the open
  frame and `say` are havluma/vessel's package `open`, used as a library (the oar in-process, no
  `oar.exe`). Its open is declared in `vessel.toml`: `[open.say]`, kind `say`, `token = "LOOKOUT_TOKEN"`.
- The image is made by `vessel pack examples/lookout`: this folder is a Go module with a main
  package, so it becomes the image's runner, with the vessel's files at `/vessel` (the folder it
  serves; `lookout [vessel serve] [<dir>]`, default `$LOOKOUT_DIR`, else this folder).
- `go.mod` here is its own module, using havluma/oar, carrier and vessel as modules
  (public, fetched as usual by the build).
- It listens on `$PORT` (default 8080); TLS is ended by the host's ingress (`--cert` and
  `--key` would make it speak TLS itself).
- The container's disk is not kept: after a restart it starts with an empty log, its first round
  looks back one interval, and `memory.md` starts again from the image.

## What it watches

Every `LOOKOUT_EVERY` (1 h) one round, over the time since the last one (`jobfail`: the last 48 h):

| check | where | key |
|---|---|---|
| server errors | `AppRequests`, `ResultCode >= 500` | `5xx <operation> <code>` |
| exceptions | `AppExceptions` by `ProblemId` (else type), one outer message | `exception <problem>` |
| failed dependencies | `AppDependencies`, `Success == false` | `dependency <target> <code>` |
| restarts, crashes, OOM, failed probes | `ContainerAppSystemLogs_CL` (`Reason_s`, `Log_s` via `column_ifexists`) | `system <app> <reason>` |
| failing Container App jobs | `ContainerAppSystemLogs_CL` over the last 48 h (not since the last round), per `JobName_s`: `Reason_s` `DeadlineExceeded`/`BackoffLimitExceeded` > 0 and `Completed` 0 | `jobfail <job>`: count = failed runs; started/completed/failed only in the sample; a key that stays true goes in a round once per 24 h |
| slow requests, slow dependencies, 4xx bursts | `AppRequests` p95 `DurationMs` >= 3 s (n >= 5); `AppDependencies` p95 >= 5 s (n >= 5); `AppRequests` 400-499 but 401, n >= 50 | `slow <operation>`, `slowdep <type> <target>`, `4xx <operation> <code>` (p95 ms only in the sample, not the key) |
| URLs | GET each of `LOOKOUT_URLS`: not 2xx/3xx, or no answer in 5 s | `down <url>` |
| Azure SQL DB metrics (only with `LOOKOUT_SQLDB`) | Azure Monitor metrics of that database, 5-min points, Maximum/Total: `cpu_percent` max >= 80, `deadlock` total >= 1, `connection_failed` total >= 10, `workers_percent` max >= 80 (no `dtu_consumption_percent`: a vCore database has none) | `dbcpu`, `deadlock`, `dbconnfail`, `dbworkers`: count = 5-min points over the line (deadlock: the total); the max only in the sample; only closed points (ended 3+ min ago: Azure writes them late), each counted once (dbconnfail: >= 10 failed connections within one 5-min point) |
| Query Store (only with `LOOKOUT_SQL`) | that database's Query Store, the last hour (intervals that started in it) against the 7 days before, executions weighted: avg >= 2000 ms with n >= 5; avg >= 3x the prior avg and >= 500 ms with n >= 5 and prior n >= 20; runs aborted or failed (execution_type 3 or 4) in the intervals that ended within the last hour, n >= 1 | `qsslow <query_id>`, `qsregress <query_id>`: count = last-hour executions; the avg ms (and ratio) only in the sample; `qsabort <query_id>`: count = aborted/failed runs, the max duration ms only in the sample; never the query text; each query_id once per Query Store interval, at most 5 per key |

Each round is ONE raw line in `watch.log`: every key with its count (`round: 8 checks, 1 URLs ·
<key>: <n> | …`). The program does not decide what is new or bad: it hands the line to the vessel
(`(round from watcher · prod) <line>`, the same oar session path as `/say`, never while a `/say`
talk runs), which judges it with its purpose (PURPOSE.md, "How I judge a round"): quiet, watch
(a note in `memory.md`) or problem (one line in `voice.log`). A failed judgement is an `unsure`
line and the next round runs as usual. A round that brings nothing new (no key, or exactly the
keys of the last judged round with no count higher) is not handed to the vessel: its line ends
in `· skipped (quiet)`, no model call. Each model turn logs its tokens (`tokens: input …, output
…, cache_read …, cache_write …`) to the container log.
Only counts, operation names, exception types and status codes are written: a key is cut to
80 characters, runs of 4+ digits and digit groups split by spaces, dashes or dots become `#`,
e-mail addresses (with a name beside them) and GUIDs are dropped. Customer data
never leaves production. The workspace is read with the query API (`POST /v1/workspaces/<id>/query`)
and a token of the container's managed identity (`IDENTITY_ENDPOINT`, `IDENTITY_HEADER`, set by
Container Apps); nothing else in Azure is called, nothing is written there.

Issue filing is on when `LOOKOUT_ISSUES_TOKEN` is set (unset: no issues). A key that is in 2
consecutive rounds or more is filed; a key missing from a round starts again from 0 (kept in
the process only). At most 5 keys are filed per round, the longest held first (ties: by key),
so a first round after a deploy cannot flood. A key of a check with a span (jobfail) counts a
round only when it is put in it; while the 24 h rule keeps it out its count stays. Unsure keys
(a check that could not run) are never filed. A filing error is an `unsure` line in `watch.log`;
the round goes on. The filer files one GitHub issue per key (title `lookout: <key>`,
label `lookout`). An issue or comment says only the system (`LOOKOUT_SYSTEM`), the signature
(the key), the count this round, first/last seen (UTC) and a fixed hint: never message text,
not even cleaned (that stays in `watch.log`). A key whose issue is open gets a comment at most
once per 24 h (a key that flaps does not comment on every return); the time and count of the
last comment are kept per key in `memory.md`, below a marker line, written under the one lock
the `remember` tool of the say conversations also takes. Before commenting the issue is read:
closed, it is forgotten and the key filed as a new issue.

## Environment

| variable | |
|---|---|
| `LOOKOUT_WORKSPACE` | Log Analytics workspace id (required) |
| `LOOKOUT_URLS` | comma list of URLs that must answer (optional) |
| `LOOKOUT_SQLDB` | resource id of an Azure SQL database whose metrics are checked (optional; unset: no metrics check, 8 checks; set: 9). The identity needs Monitoring Reader on it |
| `LOOKOUT_SQL` | `<server>/<database>` (e.g. `myserver.database.windows.net/mydb`) whose Query Store is checked (optional; unset: skipped; set: one check more). The identity needs a database user with VIEW DATABASE STATE; one connection per round, 30 s timeout |
| `LOOKOUT_SQL_AUTH` | its fedauth, default `ActiveDirectoryManagedIdentity`; `ActiveDirectoryDefault` for a run on your machine (az login) |
| `LOOKOUT_EVERY` | time between rounds, default `1h`, at least `1m` |
| `AZURE_CLIENT_ID` | client id of a user-assigned managed identity (optional; else the system-assigned one) |
| `LOOKOUT_ISSUES_TOKEN` | fine-grained GitHub token, Issues: write on the watched repositories only (optional; unset: no issues) |
| `LOOKOUT_ISSUES_REPO` | `owner/name` an issue goes to by default (a dev/test repository first) |
| `LOOKOUT_ISSUES_ROUTES` | `word=owner/name,...`: a key containing the word goes to that repository |
| `LOOKOUT_SYSTEM` | the watched system's name in issues (optional, default `production`) |
| `LOOKOUT_TOKEN`, `ANTHROPIC_API_KEY`, `PORT` | its open's bearer token, the model, the port |

Roles: the managed identity needs **Log Analytics Reader** on the workspace, nothing else (with
`LOOKOUT_SQLDB`: Monitoring Reader on the database; with `LOOKOUT_SQL`: a database user with CONNECT and VIEW DATABASE STATE).

## The message

The same shape the vessels use between each other: a head line, then the text.

```
[ask from ada · tonight]
what happened tonight?
```

`POST /say` with the header `Authorization: Bearer <token>` and that as the body (a body with no
head line is taken as a plain `tell`). The reply (HTTP 200) is in the same shape, from the lookout:

```
[tell from lookout → ada · tonight]
Quiet until 03:12, then 14 server errors on POST /api/orders ...
```

If the vessel cannot answer (model down, timeout) the status is 502 and the reply is an `unsure`.
`GET /healthz` answers `ok` without a token. 401 without the right token. Messages are answered
at the same time (each its own conversation), also while a watch round runs.

```sh
curl -sS -X POST "$LOOKOUT_URL/say" -H "Authorization: Bearer $LOOKOUT_TOKEN" \
     --data-binary $'[ask from ada · tonight]\nwhat happened tonight?'
```

## The outbox: when it speaks first

In the container nobody reads `voice.log`. So whatever the lookout says with its `say` tool (a
problem, once, as its purpose asks) is also kept as one numbered note in `outbox.jsonl` beside
`watch.log` (one JSON object per line: `id`, `at`, `kind`, `about`, `text`; the last 200 notes;
ids only grow, also across restarts). `GET /outbox?after=<id>` with the same bearer token as
`/say` (`[open.outbox]` in vessel.toml) returns the notes after that id, oldest first, newest
last, one per line: the id, a space, then the carrier message on one line (its head line, a
space, its text):

```
7 [learned from lookout · prod] 14 server errors on POST /api/orders since 03:12
8 [need from lookout · prod] the orders URL is down since 03:20
```

No `after` (or `after=0`) gives all it keeps; nothing new is an empty 200. Remember the last id
and ask again with it. Split a line at its first space for the id; the rest is `msg.Format`'s
head line and text joined by one space (put the newline back after the first `]` to `msg.Parse` it).

```sh
curl -sS "$LOOKOUT_URL/outbox?after=6" -H "Authorization: Bearer $LOOKOUT_TOKEN"
```

## Try it on your machine, without a model

```sh
cd examples/lookout
go test ./...                                    # its open from vessel.toml, the watcher with a fake identity, workspace and URLs
go build -o lookout . && LOOKOUT_TOKEN=test PORT=8080 ./lookout --dry-run   # serves this folder
# another shell: the curl above with LOOKOUT_URL=http://localhost:8080 and the token "test"
```

With a model and the watcher (no `--dry-run`): `ANTHROPIC_API_KEY`, `LOOKOUT_TOKEN`,
`LOOKOUT_WORKSPACE` and a managed identity (so in Container Apps), then `./lookout`.

## Carrying it

`vessel pack examples/lookout` makes an OCI image (this folder is a Go module with a main package,
so the lookout itself is the runner); any container host runs it. Its secrets are given as
environment variables by the host, never in a file: `LOOKOUT_TOKEN` (a long random bearer token
for its open), `ANTHROPIC_API_KEY` (the model) and, to file issues, `LOOKOUT_ISSUES_TOKEN`.
`LOOKOUT_WORKSPACE` says what it watches; it does not start without it. Give the container a
managed identity with Log Analytics Reader on that workspace (and, with `LOOKOUT_SQLDB`, Monitoring
Reader on the database). Run one replica,
always on: the watcher and the log live in that one process.
