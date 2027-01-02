package runner

// A harbor in two homes: the one that does not hold the voice to the captain (voiceBy names the
// sibling that does) waits personWait after his words for that sibling's answer in its mirror
// (run/mirror/<sibling>.log), and only then answers itself. The wait is one of its waits
// (run/waits.json, Person and Sib set); fireWaits ends it silently when the sibling answered.
//
// The person's name is [vessel] person (vessel.Manifest.PersonName, default "captain"): every
// text that names the person is built from it, so a harbor that sets it keeps its texts.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

// personRole is the role value the person's words carry (From/To): "captain" is written; "erik" is still read (isPerson).
const personRole = "captain"

// isPerson tells whether role value s names the person: the old value or the new one, any case.
func isPerson(s string) bool {
	return strings.EqualFold(s, "erik") || strings.EqualFold(s, "captain")
}

// personOf is the person's name of the vessel in dir (vessel.DefaultPerson when its manifest is not read).
func personOf(dir string) string {
	m, _ := vessel.Read(dir)
	return m.PersonName()
}

// personRef is how prose names the person: a role noun (lower case, "captain") takes "the", a
// name ("Ada") stands alone.
func personRef(name string) string {
	if r := []rune(name); len(r) > 0 && unicode.IsLower(r[0]) {
		return "the " + name
	}
	return name
}

// personSlug is the person's name in file names, trace events and the lane's head: lower case,
// a run of anything but letters and digits one "-".
func personSlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
		} else if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// personIDRes caches personIDRe by name.
var personIDRes sync.Map

// personIDRe begins the line before the person's words in an inbox message: "(id <id>)", then
// "<name>: ".
func personIDRe(name string) *regexp.Regexp {
	if re, ok := personIDRes.Load(name); ok {
		return re.(*regexp.Regexp)
	}
	re := regexp.MustCompile(`(?m)^\(id (\d+)\)\r?\n` + regexp.QuoteMeta(name) + `: `)
	personIDRes.Store(name, re)
	return re
}

// personIDs are the ids of the person's (name's) words in a turn's prompt.
func personIDs(name, prompt string) []string {
	var ids []string
	for _, m := range personIDRe(name).FindAllStringSubmatch(prompt, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// personFirst is whether text begins with the person's (name's) own words, from the console or by a
// channel: a message of anyone else that only quotes such a line does not.
func personFirst(name, text string) bool {
	loc := personIDRe(name).FindStringIndex(text)
	return loc != nil && loc[0] == 0
}

// personWait is how long the other home leaves the person's words to the sibling that holds the voice.
const personWait = 5 * time.Minute

// mirrorOf is the path of sibling sib's mirror in dir.
func mirrorOf(dir, sib string) string { return filepath.Join(dir, "run", "mirror", sib+".log") }

// answeredAt is the time of the first tell to the person in the mirror at path at or after since (zero: none).
// Inbox ids differ per home, so the match is by time.
func answeredAt(path string, since time.Time) time.Time {
	b, _ := os.ReadFile(path)
	for _, l := range strings.Split(string(b), "\n") {
		v, ok := msg.ParseVoice(strings.TrimRight(l, "\r"))
		if ok && v.Kind == msg.Tell && isPerson(v.To) && !v.Time.Before(since.Truncate(time.Second)) {
			return v.Time
		}
	}
	return time.Time{}
}

// lastPerson is the time of the person's latest line in the voice at path not after until (zero: none).
func lastPerson(path string, until time.Time) (at time.Time) {
	ls, _, _ := msg.ReadVoice(path, 0)
	for _, l := range ls {
		if isPerson(l.From) && !l.Time.After(until) {
			at = l.Time
		}
	}
	return at
}

// waitedOut: the person's latest line in the voice at path came by a channel, and words of his by one have
// waited personWait with no answer since in the mirror of the sibling that holds the voice.
func waitedOut(path, mirror string, now time.Time) bool {
	ls, _, _ := msg.ReadVoice(path, 0)
	var latest bool
	var waited time.Time
	for _, l := range ls {
		if isPerson(l.From) {
			if _, latest = viaOf(l); latest && now.Sub(l.Time) >= personWait {
				waited = l.Time
			}
		}
	}
	return latest && !waited.IsZero() && answeredAt(mirror, waited).IsZero()
}

// viaAsked is the time of the person's latest line in my voice when it came by a channel and is one of those
// a turn answers (re: "re: <id>, ..."), else zero: news of my own is no answer to it.
func viaAsked(dir string, m vessel.Manifest, re string) (at time.Time) {
	ls, _, _ := msg.ReadVoice(m.VoiceFile(dir), 0)
	for _, l := range ls {
		if isPerson(l.From) {
			at = time.Time{}
			if _, ok := viaOf(l); ok {
				at = l.Time
			}
		}
	}
	for _, id := range strings.Split(strings.TrimPrefix(re, "re: "), ", ") {
		if !at.IsZero() && arrival(dir, m, id, time.Time{}).Equal(at) {
			return at
		}
	}
	return time.Time{}
}

// arrival is when the person's words with id came: the time of their line in my voice (now when not found).
func arrival(dir string, m vessel.Manifest, id string, now time.Time) time.Time {
	var off int64
	if _, err := fmt.Sscan(id, &off); err == nil {
		if ls, _, err := msg.ReadVoice(m.VoiceFile(dir), off); err == nil && len(ls) > 0 && isPerson(ls[0].From) {
			return ls[0].Time
		}
	}
	return now
}

// answeredLine says the person's (name's) words id were answered by sib at at.
func answeredLine(name, id, sib string, at time.Time) string {
	return fmt.Sprintf("%s %s: answered by %s at %s", name, id, sib, at.Format("15:04:05"))
}

// unansweredThen is the message of a person wait that fires: sib did not answer the person's (name's) words id.
func unansweredThen(name, id, sib string) string {
	return fmt.Sprintf("%s %s unanswered by %s after %s: answer him now (answer tool)", name, id, sib, "5 min")
}

// personAnswered is the answered line of a person wait w whose sibling answered ("" when not, or not one).
func personAnswered(dir string, w vessel.Wait) string {
	if w.Person == "" {
		return ""
	}
	if at := answeredAt(mirrorOf(dir, w.Sib), w.Until.Add(-personWait)); !at.IsZero() {
		return answeredLine(personOf(dir), w.Person, w.Sib, at)
	}
	return ""
}

// personFallback, in a home whose sibling holds the voice and is mirrored here, ends the person
// waits the sibling answered meanwhile and arms one for each of the person's words in prompt it
// has not answered yet; it is the answered lines for the turn ("" none).
func personFallback(dir string, m vessel.Manifest, prompt string, now time.Time) string {
	sib := voiceBy(dir)
	if sib == "" || !exists(mirrorOf(dir, sib)) {
		return ""
	}
	var lines []string
	if ws := vessel.Waits(dir); len(ws) > 0 {
		_ = vessel.ChangeWaits(dir, func(ws []vessel.Wait) (keep []vessel.Wait) {
			for _, w := range ws {
				if l := personAnswered(dir, w); l != "" {
					lines = append(lines, l)
				} else {
					keep = append(keep, w)
				}
			}
			return keep
		})
	}
	name := m.PersonName()
	for _, id := range personIDs(name, prompt) {
		since := arrival(dir, m, id, now)
		if at := answeredAt(mirrorOf(dir, sib), since); !at.IsZero() {
			lines = append(lines, answeredLine(name, id, sib, at))
			continue
		}
		_, _ = vessel.AddWait(dir, vessel.Wait{By: personRole, Until: since.Add(personWait), Person: id, Sib: sib, Then: unansweredThen(name, id, sib)})
	}
	if len(lines) == 0 {
		return ""
	}
	return "\n\n(" + strings.Join(lines, "\n") + ")"
}
