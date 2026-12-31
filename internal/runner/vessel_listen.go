package runner

// vessel listen <dir> [--since t]: the listening side of a vessel. It prints the voice lines
// of the vessel (voice.log, carrier messages, see havluma/vessel FORMAT.md), said by the carrier
// for a terminal: the kind in colour when stdout is a terminal, wrapped to its width.

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar/cli"
	"github.com/havluma/vessel"
	xterm "golang.org/x/term"
)

// parseSince reads --since: a time (RFC 3339), a day (2026-11-18, from its start) or how long ago
// (90m, 2h). Empty is the start of time.
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation("2006-01-02", s, now.Location()); err == nil {
		return t, nil
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	return time.Time{}, usageError{fmt.Sprintf("--since %q: use a time (2026-11-18T09:00:00+01:00), a day (2026-11-18) or a time ago (2h)", s)}
}

// listen prints the voice lines of the vessel in dir that are not older than since.
func (a *app) listen(_ context.Context, args []string) error {
	dir := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") { // the folder may come first
		dir, args = args[0], args[1:]
	}
	fs := a.flags("listen")
	since := fs.String("since", "", "only what was said since: a time, a day (2026-11-18) or a time ago (2h)")
	if err := parse(fs, args); err != nil {
		return err
	}
	if dir == "" && fs.NArg() == 1 {
		dir = fs.Arg(0)
	} else if dir == "" || fs.NArg() != 0 {
		return usageError{"vessel listen takes one folder: vessel listen <dir> [--since t]"}
	}
	now := time.Now()
	from, err := parseSince(*since, now)
	if err != nil {
		return err
	}
	dir, _ = filepath.Abs(dir)
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	lines, _, err := msg.ReadVoice(m.VoiceFile(dir), 0)
	if err != nil {
		return err
	}
	width, color := 100, false
	if f, ok := a.out.(*os.File); ok && cli.IsTerminal(f) {
		color = os.Getenv("NO_COLOR") == ""
		if w, _, err := xterm.GetSize(int(f.Fd())); err == nil && w > 0 {
			width = w - 1
		}
	}
	n := 0
	for _, v := range lines {
		if v.Time.Before(from) {
			continue
		}
		if v.From == "" { // a line of the first format has no name
			v.From = m.Name
		}
		fmt.Fprintln(a.out, voiceBlock(v, now, width, color))
		n++
	}
	if n == 0 {
		fmt.Fprintf(a.errOut, "%s has said nothing new.\n", m.Name)
	}
	return nil
}

// voiceBlock is one voice line as the carrier says it for a terminal, with when it was said before
// the head line (the time of day, and the date when it is not today).
func voiceBlock(v msg.Voice, now time.Time, width int, color bool) string {
	t := v.Time.In(now.Location())
	stamp := t.Format("15:04")
	if t.YearDay() != now.YearDay() || t.Year() != now.Year() {
		stamp = t.Format("01-02 15:04")
	}
	pad := strings.Repeat(" ", len(stamp)+1)
	rows := strings.Split(msg.Terminal(v.Message, max(width-len(pad), 20), color), "\n")
	for i, r := range rows {
		if i == 0 {
			if color {
				rows[i] = "\x1b[2m" + stamp + "\x1b[0m " + r
			} else {
				rows[i] = stamp + " " + r
			}
		} else if r != "" {
			rows[i] = pad + r
		}
	}
	return strings.Join(rows, "\n")
}
