# phone: a chat page to a vessel, for a phone

A small private page: the conversation between a vessel and its person, and a box to write in. It is a
channel, a program of its own beside the vessel.

## What a channel is

A channel carries a person's words to a vessel and the vessel's words back. It knows the vessel only by two
commands, its two doors, and never reads or writes a file in its folder:

- In: `vessel append --via <channel> --key <id> --file - <dir> words`, with the words on standard input.
  The same key is taken once, so a channel may try again.
- Out: `vessel follow <dir> --talk [--after <place>] [--last n]`: the conversation, one JSON object a line,
  `{"place": "...", "me": true, "time": 1767351600000, "text": "...", "via": "phone"}`. `place` is where to go
  on from (`--after`). `{}` comes every 10 s: 30 s without a line means the follow is dead, start another.

So another channel (a chat bot, a mail box) is another such program; the vessel needs no change for it.
This one may be restarted at any time, and so may the vessel: words sent while the vessel is down wait in its inbox.

## Run it

It needs a `vessel` command that has these two doors.

```sh
go build -o ~/.local/bin/phone ./channels/phone
phone --dir ~/vessels/home --login ada@example
tailscale serve --bg 8377
```

Then open `https://home.example.ts.net` (the machine's name in your tailnet) on the phone.

- `--dir`: the vessel's folder.
- `--login`: the one Tailscale login let in.
- `--addr`: the loopback address and port to listen on (`127.0.0.1:8377`).
- `--vessel`: the vessel command (`vessel`, from the PATH).

A wrong setting, or a port that is taken, is one line and exit 1. What is said is never logged.

## Who gets in

`tailscale serve` ends https and says who asks in the header `Tailscale-User-Login`. Never put another proxy
before the page that lets a client set that header. A program on the machine itself could set it too, so
on Linux only a connection of root's gets in (tailscaled runs as root), all others are answered 403.
**On other systems there is no such check**: there any program on the machine can read and write as the person.

## As a service

`~/.config/systemd/user/phone.service`, then `systemctl --user enable --now phone` (and once
`loginctl enable-linger`, so that it runs without a login):

```ini
[Unit]
Description=the phone page of my vessel

[Service]
ExecStart=%h/.local/bin/phone --dir %h/vessels/home --login ada@example --vessel %h/.local/bin/vessel
Restart=always
RestartSec=10

[Install]
WantedBy=default.target
```
