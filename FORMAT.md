# The manifest: `vessel.toml`

A folder with only a `PURPOSE.md` is a vessel too, with no manifest: its name is the folder's, its
purpose the first line of PURPOSE.md, its memory `memory.md`, and nothing allowed (no acts, no
commands). Write a manifest when it needs more. The manifest is one plain text file per vessel, at its root, in [TOML](https://toml.io). Every table is optional
except `[vessel]`; a missing table means "nothing declared", and a runner treats it as closed
(nothing allowed). Paths are relative to the vessel's folder and use `/`. No values of secrets,
ever. Nothing here is code: it is read by a person first, then by a runner.

```toml
[vessel]
name    = "ada"
kind    = "deckhand"
born    = 2026-11-17
purpose = "merge three pull requests in order and wait for CI"
```

## `[vessel]`: who this is
- `name`: short, unique where the vessel lives; also its folder name.
- `kind`: `harbor` (long-lived, carried), `island` (born with a task, washed when landed),
  `deckhand` (one chore) or `keeper` (long-lived with one standing purpose and no task to end:
  it keeps watch, or keeps something going).
- `born`: a date (or date-time) it was made.
- `purpose`: one sentence: why it exists. A runner puts it first when the worker starts, and a
  vessel with no purpose is not valid.
- `work`: the folder it works in, when that is not its own (an absolute path, e.g. a git worktree
  its parent made). Its state (this file, memory, voice) stays in its own folder, beside it, so
  the work folder holds only the work. Without it, it works in its own folder.
- `person`: a harbor's name for the person it answers (default `captain`). Their words reach its
  inbox as lines `<person>: <text>`, and its intro, its answer tool and its answer texts name them
  so; a role noun (lower case) is said with "the" ("the captain"), a name stands alone.

## `[needs]`: what it must have to run
- `runner`: the loop that reads the vessel, with a version range: `"oar >= 0.3"`.
- `model`: the model it thinks with: a model id (`"claude-opus-5-6"`), an alias (`"opus"`, `"sonnet"`,
  `"haiku"`: the newest of the family, the oar's `ModelAliases`) or `"provider/model"`; none or
  `"default"`: the oar's default (`"sonnet"`). A turn takes its model from here only; a spawned child
  without one gets `model = "sonnet"` written.
- `tools`: a table of name = version pin: `{ git = ">= 2.40", gh = "*" }`. The tool is installed from
  its source of truth, never copied from another machine.
- `repos`: what it works on: `["havluma/vessel"]`.
- `steps`: how many model calls one turn may make at most: `steps = 20` (default 40).
- `url`: where its `"provider/model"` answers when the runner's settings do not name that provider
  (a local Ollama: `url = "http://localhost:11434/v1"`). An optional `[provider]` table says more:
  `protocol` (`"openai"`, the default, or `"anthropic"`), `url`, `key_env` (the variable of its key),
  `max_tokens_field`, `tools` (`"json"`: no native tool calls) and `[provider.header]`.

```toml
[needs]
runner = "oar >= 0.3"
model  = "default"
repos  = ["havluma/vessel"]
tools  = { git = ">= 2.40", go = ">= 1.22" }
```

## `[content]`: what it holds
Each is optional: a path (file or folder) inside the vessel. A path that does not exist is a
mistake in the manifest.
- `self`: its own words about who it is.
- `anchors`: what must never be lost when its memory is compacted.
- `words`: the shared dictionary it reads.
- `memory`: what it has learned, kept across tasks.
- `journal`: dated notes of what it did and why.
- `voice`: its voice, an append-only file of what it says while it works (see "Voice" below).
- `conversation`: its running conversation and checkpoint.
- `tools`: tools it carries itself.
- `skills`: how-to notes it can load; a list if there are several folders.
- `worktree`: where it changes code; grows inside the vessel.
- `view`: how its state is shown to it at the start of a turn (a template).

```toml
[content]
self    = "SELF.md"
memory  = "memory.md"
journal = "journal/"
skills  = ["skills/"]
```

## `[allowed]`: what it may do and touch
Anything not listed is not allowed.
- `files`: `{ read = [globs], write = [globs] }`, relative to the vessel unless the glob starts with
  `/` or `~` (then it is outside the vessel, so name it plainly).
- `commands`: the commands it may run, by name, with an optional argument pattern: `"git status"`,
  `"gh pr *"`. A command not listed is refused by the runner. `*` matches anything; a command
  with several parts (`a | b`, `a && b`, `a ; b`) is allowed when every part is; a runner also
  refuses redirections, substitutions (`$(...)`, backticks, `$VAR`) and line breaks, so a pattern
  cannot be stretched into something else. A pattern without `*` may be the whole command, quotes
  and pipes inside it too. For a vessel that only looks, list read-only commands and nothing else.
  The vessel runner reads only `write`: globs relative to its work folder (`*` within a folder,
  `**` across). With any, it gets the edit and write tools, which change only matching files
  in its work folder; without, it changes nothing but its memory (remember) and voice (say).
- `network`: hosts it may reach: `["github.com"]`.
- `acts`: what in the world it may *act* on (change, send, call), by act name: `["github", "spawn"]`.
  `say`: its say tool takes a recipient (`to`, a vessel's name) and a kind, and the runner
  delivers it itself (`vessel say`: the recipient's run/inbox, a line in its own voice, then
  `vessel up`) under the common rule: a child speaks to its parent only, a keeper to keepers,
  its own children and the harbor (`$VESSEL_HARBOR`), only the harbor to the captain; a turn that
  heard lifted lines (hop 1) says nothing to others. A message is never a shell command.
  Reaching a host is not acting on it. The runner gives the vessel the tools of its allowed acts
  (each tool says the act it serves) and refuses the rest: a tool of an act not listed is never
  offered.
- `vessels`: other vessels it may talk to, by name: `["harbor"]`.

```toml
[allowed]
files    = { read = ["**"], write = ["work/**"] }
commands = ["git *", "gh pr *", "go test *"]
network  = ["github.com"]
acts     = ["github"]
vessels  = ["harbor"]
```

## `[open.<name>]`: how the outside reaches it
One table per way in; nothing undeclared is open. A runner opens exactly these (`vessel serve`, or
the vessel's own program with the same frame), and a table it cannot open stops the start.

```toml
[open.journey]
kind   = "pages"   # the form: a name that points to code
public = true      # or token = "<ENV VAR>"
path   = "/"       # optional, default /<name>
limits = { size = "4k", rate = "60/min", time = "90s" }   # optional
```
- `kind`: the name of the code that answers. Built in: `say` (a carrier message in, the reply
  out, one at a time; a reply it cannot give is an `unsure`) and `voice` (GET: the voice as
  Server-Sent Events, a line an event with its line number as id, resumed after `Last-Event-ID`,
  then live). A vessel's own program registers
  others (for example `pages`, `openai`). A kind with no code stops the start.
- `public = true` or `token = "<ENV VAR>"`: exactly one of the two, else the vessel does not start.
  The token is the *name* of an environment variable holding a bearer token, never its value; it
  is compared as a hash. A token whose variable is not set stops the start.
- `path`: a prefix that starts with `/`. The open owns that path and everything below it (at a
  `/`); when several match, the longest wins. No wildcards, no patterns. Two opens may not claim
  one path. A path nobody owns gives 404. `/healthz` belongs to the host and is always open.
- `limits`: optional. `size` (largest body: bytes, or `4k`, `1m`), `rate` (`<count>/<s|min|hour|day>`,
  counted per open, in memory) and `time` (a duration: the most one request may take). Over a
  limit the open answers calmly in its own form (say: an `unsure`; pages: a quiet page), never a
  bare 500.
- Any other key is the kind's own setting (fardluma's `footer`, `footer_url`, `footer_after`).

Each request leaves one record: time, open, outcome, size and duration. Never what was written or
answered.

## `[secrets]`: names only, sealed
Never values. The runner opens a secret at run time, only for a command or act the manifest allows.
- `names`: the secrets it may be given: `["github-token"]`.
- `sealed`: `true` when the vessel carries them locked (a sealed file inside); `false` means the
  secrets are only named, and entered again on each machine.
- `key`: where the key lives, as a keystore reference, never a path to a key file in the vessel:
  `"keystore:windows-credential-manager/vessel-ada"`, `"keystore:owner"`.
- `file`: the sealed file, when `sealed = true` (the format is under "Sealed files (the safe)" below).

```toml
[secrets]
names  = ["github-token"]
sealed = true
file   = "secrets.sealed"
key    = "keystore:windows-credential-manager/vessel-ada"
```

## `[outside]` (for a vessel not yet whole)
A vessel promises to be whole; a home that grew before the format is not. `[outside]` is the honest
list of its pieces that still live elsewhere, so that nothing is forgotten when it moves. Each entry
is `name = { where = "…", travels = "…" }`; `travels` is a short word: `remote`, `friends`, `no`,
`rebuilt` or `again` (entered again on the new machine). The goal is an empty `[outside]`.

## `[wash]`: what it leaves behind
What is kept when the vessel is washed away. This is still open; we learn it from the first ones.
It starts with three, each a path inside the vessel, or `false`:
- `lessons`: what it learned that others should know.
- `saga`: one line for the record of what happened.
- `followups`: work it noticed and did not do.

```toml
[wash]
lessons   = "lessons.md"
saga      = "saga-line.txt"
followups = "followups.md"
```

## `[every]`: commands on their own clock
Named shell commands a live vessel runs between turns: no model turn, no tokens. They run as a
`--when-cmd` does (its `[allowed]` commands). `every` is a Go duration, 1m at least; the first run
comes one interval after the vessel starts. The last run is in `run/every-<name>.last` (a restart
does not re-run at once); the output is appended to `run/every-<name>.log` (about 200 KB, the
oldest half goes). A failing command logs its error and keeps its clock.

```toml
[every]
friendcare = { run = "maren friend care", every = "30m" }
trim       = { run = "maren tide --trim", every = "1h" }
```

## `[deckhand]`: how a harbor's deckhands commit
The git identity a harbor's deckhands commit with, set per deckhand process (the global git config
stays as it is). `git_name` and `git_email` (both, else no identity is set and git's own config
applies); `git_url_prefix`: only in clones whose remote URL starts with it (none: in every repo).

```toml
[deckhand]
git_name       = "bot"
git_email      = "bot@example.com"
git_url_prefix = "https://github.com/example-org/"
```

## Channels
A channel is a program beside the vessel that carries its person's words in and its words to the person
out: the console, or a page on a phone ([channels/phone](channels/phone/README.md)). It is no part of
the vessel and has nothing in `vessel.toml`. It knows two commands, and no file of the folder:

- In: `vessel append --via <channel> --key <id> <dir> words <text|--file ->`. The words go to the inbox and
  the voice, whose line names the channel: `[tell from captain → harbor · via phone]`. The same key is
  taken once and answered the same.
- Out: `vessel follow <dir> --talk [--after <place>] [--last n]`. One JSON object a line, `{"place", "me",
  "time", "text", "via"}`: the person's lines and the tells to the person, no other voice line, from this
  home's voice and its siblings' mirrors by time, the same words in two homes once. `time` is in Unix
  milliseconds, `via` the channel (`""`: the console), `place` where to go on from. `{}` comes once all is
  out, then every 10 s: a reader that hears nothing for 30 s has lost its follow.

A sibling that follows this home takes words by any channel (`via ...`) as said to it too; those older than
5 minutes by then start no turn there, as this home answers them. Words by a channel that the sibling
with the voice leaves for 5 minutes are answered here; what one home answered the other does not answer again.

## Voice
The `voice` file is how a vessel speaks to whoever listens (a person, the harbor, another
vessel). It is only ever appended to, and it is made of **carrier messages**
([havluma/carrier](https://github.com/havluma/carrier), package `msg`): one message per line, so it
can be read, grepped and tailed.

```
2026-11-18T23:40:12+01:00 [need from wick · disk] C: has 21G free of 237G (92% used); the owner should free space there
2026-11-18T23:41:00+01:00 [learned from wick] the Go build cache grows about 1G a week
2026-11-18T23:42:30+01:00 [made from wick · round] looked at disk, Go and npm caches, load
2026-11-18T23:43:10+01:00 [made from wick] "first line\nsecond line"
```
`<time (RFC 3339)> [<kind> from <who> · <about>] <text>`:
- the **head line** is the message's head line: the kind, who says it (the vessel's name) and, after
  a `·`, what it is about (optional); brackets and line breaks in them are made harmless;
- the **text** is what is said. When it fits on the line it is written as it is. A text with a line
  break or another control character, or one that starts with `"`, is written as a **JSON string**
  (`"first line\nsecond line"`), so a line is always one line and reads back the same. A message
  with no text ends at the head line.

`kind` is one of
- `need`: what it needs, from the machine or from someone (a thing to be done, by whom);
- `ask`: a question for whoever listens;
- `learned`: a lesson, a rate, something it now knows;
- `made`: what it did (for a vessel that only looks: what it looked at). A `made` line about
  `state` (`[made from x · state] PR #930 green`) says where it stands now, in one line: a list
  shows the last one (the say tool's kind `state` writes it).
- `words`: a piece of what the model says in a turn, written as it comes (about: the turn; the
  text always a JSON string): the pieces of one turn in a row, joined as they are, are its words.

The carrier's other kinds (`tell`, `ripple`, `promise`, `done`, `unsure`) are valid too, for a vessel
that has use for them. A line that is not a message is skipped by a listener.

The first format of voice.log, `<time> needs|asks|learned|made: <one line>`, is still read (`needs`
as `need`, `asks` as `ask`, no name), so a log that began that way goes on in the new one.

The runner writes the lines (the worker asks to say something), so the file stays append-only
and one line each. Listeners read it as it grows, from where they stopped (`msg.ReadVoice` keeps a
byte offset, and reads whole lines only), and say it for their own listener with the carrier:
`msg.Terminal` for a person, `msg.Plain` for a work repo, `msg.JSON` for a program. What is heard
may flow on to a pool, to other vessels, and back to the vessel itself. From the vessel command:
`vessel listen <dir> [--since <time>]`.

Examples: [wick](examples/wick/), [utter](examples/utter/), [lookout](examples/lookout/) and
[fardluma](examples/fardluma/), each a whole vessel folder.

# Sealed files (the safe)

The safe is the part of a vessel that is carried **locked**. It belongs to the vessel, not to a
host, a git service or a particular runner: any runner that reads this section can open it with
one private key, and nothing else is needed. Version 1, experimental: we adapt it where we stumble.

Not secret: the layout, the names of sealed files, who can open them (public keys), how big they
are. Secret: everything inside.

## Layout
```
sealed/
  recipients.toml     who can open: public keys only
  <name>.sealed       one sealed file per piece: secrets.sealed, marks.sealed, ledger.sealed, ...
```
`<name>` matches `[a-z0-9][a-z0-9._-]*` (at most 100 characters). The name is part of the seal: a
file renamed or moved does not open.

## Recipients: `sealed/recipients.toml`
Public and plain; safe to read anywhere.

```toml
version = 1

[[recipient]]
name        = "pc-one"
kind        = "friend"        # friend | recovery
key         = "<base64 of the 32-byte X25519 public key>"
fingerprint = "a1b2-c3d4-e5f6-0718-293a-4b5c-6d7e-8f90"
added_by    = "pc-two"        # optional
added       = "2026-11-17"    # optional
```
- `kind`: `friend` is a machine that carries the vessel. `recovery` is a key kept offline by the
  owner, on no machine, so the safe can be opened again if every friend is lost.
- **Fingerprint:** the first 16 bytes of SHA-256 over the raw 32-byte public key, as 32 lowercase hex
  digits in eight groups of four joined by `-`. This is what people compare on two screens before a
  recipient is added. A fingerprint that does not match its key makes the list invalid.
- **Recipient id** (used in sealed files): the first 16 hex digits of the fingerprint.
- **Recipients hash:** SHA-256, as lowercase hex, of the text made by taking, for each recipient, the
  line `<id> <kind> <base64 public key>` plus `\n`, sorting the lines as strings, and joining them. Names
  and dates are not in it, so renaming a friend changes nothing. The list is at least one recipient,
  no key twice.
- Not in version 1: a signature on the list. Until it exists, the first list is trusted on first use
  and a person compares fingerprints when a recipient is added. A later version may require a new
  list to be signed by a recipient of the old one.

## The sealed file: `sealed/<name>.sealed`
UTF-8 JSON, so any runner can read it. Base64 is standard base64 with padding.

```json
{
 "vessel_seal": 1,
 "alg": "x25519-hkdf-sha256-aes256gcm",
 "name": "ledger",
 "recipients_hash": "<hex>",
 "wraps": [
  { "id": "<recipient id>", "eph": "<base64 ephemeral X25519 public key>",
    "nonce": "<base64 12 bytes>", "wrapped": "<base64 wrapped file key + 16-byte tag>" }
 ],
 "nonce": "<base64 12 bytes>",
 "body": "<base64 ciphertext + 16-byte tag>"
}
```
A reader refuses a `vessel_seal` or `alg` it does not know.

**Sealing** `plain` as `name` to a list of recipients:
1. Make a fresh random 32-byte **file key** and a fresh random 12-byte **nonce**, for every seal. Never
   reuse either.
2. `body` = AES-256-GCM(file key, nonce, `plain`) with additional data (bytes of UTF-8 text)
   `vessel-seal/1` + `\n` + `name` + `\n` + `recipients_hash`.
3. For each recipient, make a fresh ephemeral X25519 key pair and a fresh random 12-byte nonce:
   - `shared` = X25519(ephemeral private, recipient public).
   - `wrap key` = HKDF-SHA256 (RFC 5869) with input `shared`, salt = ephemeral public key bytes followed
     by recipient public key bytes (32 + 32), info = `vessel-seal-v1 ` + recipient id (a space between),
     32 bytes of output.
   - `wrapped` = AES-256-GCM(wrap key, nonce, file key) with additional data `vessel-seal/1` + `\n` +
     `name` + `\n` + `recipients_hash` + `\n` + recipient id.
4. Write the file; wraps in the order of the ids.

**Opening** with a private key: compute the recipient id from its public key, find the wrap with that
id (none: not a recipient), derive the wrap key with the ephemeral public key from the wrap, open
`wrapped` to get the file key, then open `body`. Use the `name` and `recipients_hash` of the file
itself as additional data, and require that the file's `name` is the name it is asked for. Any failure
is one answer, "cannot open": wrong key, or the file, its name or its recipient list was changed.
A runner that has a recipient list it trusts also requires that its recipients hash equals the file's.

**Adding or removing a recipient** means sealing again: a new file key, a new nonce, a new list and
hash, for every file. A removed recipient keeps whatever it opened before, and old versions stay in
git history, so removing must also say which secrets to change at their source.

## Where the private key comes from
Never from inside the vessel: not in the folder, not in a gift, a mirror or a backup of it, not in a
log or a prompt. The private key is the 32-byte X25519 key (the host's own format is its business),
found, in this order of preference, in:
1. the host's keyring (Windows Credential Manager, macOS Keychain, Secret Service), under the name
   `seal-key`;
2. a key file the owner points the runner to, outside the vessel;
3. a recovery phrase typed in once (for the `recovery` recipient). Its encoding is not fixed in
   version 1; whatever it is, it yields the same kind of 32-byte private key.

The runner opens a sealed file in memory, for what the manifest's `[secrets]` and `[allowed]` permit,
and hands values to the child process; it never writes them plain, never prints them.

## Two lanes
Where a sealed file may go depends on what is inside.
- **Customer pieces** (`customer = true`): marks, ledger, conversation, notes, and anything that may
  hold a customer's data. They **never go to a git remote on GitHub**, not even sealed. They travel
  friend to friend only (a handoff, a mirror over the friend's own connection).
- **Other pieces** (`customer = false`): hosts tokens, config secrets, env files, keyring entries. Sealed,
  they may also travel through the vessel's private remote, so that a new friend needs no awake friend.

A vessel names its pieces in the manifest, in a small table per piece; a piece not named there, or
with no `customer` key, is treated as `customer = true`.

```toml
[safe.marks]
customer = true

[safe.secrets]
customer = false
```

## Logins, as an experiment
Logins of tools (`gh`, the model provider, the runner's own) may be carried sealed like any other piece,
as `customer = false`. Some are bound to their device and refuse to move; some terms may forbid copying
a login. When a login does not work on the new friend, the runner does not insist: it asks for a fresh
login there and notes that it did, so the next move knows. A login that moved and works is a
bonus, never a promise.
