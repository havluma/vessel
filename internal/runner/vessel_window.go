package runner

// The captain's window speaks to a vessel through two commands only, so ssh can stand in front of them,
// and so does every other channel (append --via, follow --talk: vessel_talk.go):
// vessel append puts his words in its run/inbox (and a line in its voice, so every window shows
// them), vessel follow streams its voice from a position. Every line follow prints carries its
// id: the byte offset where it starts in the voice file. An answer to his words says re: <id>.

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// viaName is a channel's name, viaKey its own id of the words.
var viaName, viaKey = regexp.MustCompile(`^[a-z0-9-]{1,24}$`), regexp.MustCompile(`^[!-~]{1,100}$`)

// viaOf is the channel the person's line v came by (its about is "via <channel>"); ok is false for
// none (his console).
func viaOf(v msg.Voice) (channel string, ok bool) {
	if channel, ok = strings.CutPrefix(v.About, "via "); !ok || !isPerson(v.From) {
		return "", false
	}
	return channel, true
}

// appendCmd is `vessel append <dir> <kind> <text|--file ->`: the person's words to the vessel in dir.
// It prints their id. A channel names itself (--via) and its own id of the words (--key).
func (a *app) appendCmd(args []string) error {
	fs := a.flags("append")
	file := fs.String("file", "", "read the text from this file (- standard input)")
	from := fs.String("from", "", "a sibling harbor's words (its name), not the captain's")
	via := fs.String("via", "", "the channel the words came by (a-z, 0-9 and -, at most 24)")
	key := fs.String("key", "", "the channel's own id of the words: the same one again is taken once, and answered the same")
	var words []string
	for len(args) > 0 {
		if err := parse(fs, args); err != nil {
			return err
		}
		if args = fs.Args(); len(args) > 0 {
			words, args = append(words, args[0]), args[1:]
		}
	}
	if len(words) < 2 || (len(words) < 3) == (*file == "") {
		return usageError{"vessel append <dir> <kind> <text|--file ->"}
	}
	if *via != "" && !viaName.MatchString(*via) || *key != "" && !viaKey.MatchString(*key) || *from != "" && *via+*key != "" {
		return usageError{"vessel append --via <a-z, 0-9 and -, at most 24> --key <at most 100 characters, no space>, both without --from"}
	}
	text := strings.Join(words[2:], " ")
	if *file != "" {
		var b []byte
		var err error
		if *file == "-" {
			b, err = io.ReadAll(a.in)
		} else {
			b, err = os.ReadFile(*file)
		}
		if err != nil {
			return err
		}
		text = string(b)
	}
	about := ""
	if *via != "" {
		about = "via " + *via
	}
	add := func() (int64, error) { return appendWordsAt(time.Now(), about, words[0], words[1], text, *from) }
	var id int64
	var err error
	if *key != "" {
		id, err = appendOnce(words[0], *via+" "+*key+" ", add)
	} else {
		id, err = add()
	}
	if err == nil {
		fmt.Fprintln(a.out, id)
	}
	return err
}

// appendOnce is add, once for each key in dir, whoever calls and when: run/append.keys has a line
// "<key><id>" for each key taken, and is locked meanwhile.
func appendOnce(dir, key string, add func() (int64, error)) (int64, error) {
	if _, err := vessel.Read(dir); err != nil {
		return 0, err
	}
	path := filepath.Join(dir, "run", "append.keys")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_RDWR, 0o644)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return 0, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return 0, err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if id, ok := strings.CutPrefix(l, key); ok {
			return strconv.ParseInt(id, 10, 64)
		}
	}
	id, err := add()
	if err == nil {
		_, err = fmt.Fprintf(f, "%s%d\n", key, id)
	}
	return id, err
}

// appendWords puts the person's text in dir's run/inbox ("(id <id>)" then "<person>: <text>") and
// in its voice ([<kind> from captain → <name>]; kind words is a tell); the id is where that line starts.
// With sib (a sibling harbor's name) the inbox has its message as a say puts it.
func appendWords(dir, kind, text, sib string) (int64, error) {
	return appendWordsAt(time.Now(), "", dir, kind, text, sib)
}

// appendWordsAt is appendWords of words said at at; about says on the voice line where they came from.
func appendWordsAt(at time.Time, about, dir, kind, text, sib string) (int64, error) {
	text = strings.TrimSpace(text)
	k := msg.Kind(kind)
	if kind == "words" {
		k = msg.Tell
	}
	if !k.Valid() || text == "" {
		return 0, fmt.Errorf("append needs a text and a kind of: words, ask, tell (not %q)", kind)
	}
	dir, _ = filepath.Abs(dir)
	m, err := vessel.Read(dir)
	if err != nil {
		return 0, err
	}
	voice := m.VoiceFile(dir)
	st, _ := os.Stat(voice)
	var from int64
	if st != nil {
		from = st.Size()
	}
	said := msg.Message{Kind: k, From: cmp.Or(sib, personRole), To: m.Name, About: about, Text: text}
	if err := msg.AppendVoice(voice, at, said); err != nil {
		return 0, err
	}
	id := lineAt(voice, from, msg.FormatVoice(at, said))
	if sib != "" {
		return id, deliver(dir, sib, k, text)
	}
	return id, addInbox(filepath.Join(dir, "run", "inbox"), fmt.Sprintf("(id %d)\n%s: %s", id, m.PersonName(), text))
}

// lineAt is where line starts in the file at path, looked for from offset from (another
// vessel's line may have come first); the end before it when it is not found.
func lineAt(path string, from int64, line string) int64 {
	b, _ := os.ReadFile(path)
	if from > int64(len(b)) {
		from = 0
	}
	_, rest, _ := strings.Cut(line, " ") // the time may have turned a second
	for off := from; off < int64(len(b)); {
		end := bytes.IndexByte(b[off:], '\n')
		if end < 0 {
			break
		}
		if l := string(b[off : off+int64(end)]); strings.HasSuffix(l, " "+rest) {
			return off
		}
		off += int64(end) + 1
	}
	return from
}

// followCmd is `vessel follow <dir> [--talk] [--after id] [--last n]`.
func (a *app) followCmd(ctx context.Context, args []string) error {
	fs := a.flags("follow")
	afterArg := fs.String("after", "", "the id (--talk: the place) of the last line shown: only what came after it")
	last := fs.Int("last", 0, "without --after: begin at the last n messages (words pieces not counted); 0: all")
	talk := fs.Bool("talk", false, "only the conversation with the person, from this home and its siblings' mirrors, as JSON lines")
	_ = fs.String("by", "", "a sibling harbor's live follow (its name): it holds the voice to the captain while it follows")
	var dirs []string
	for len(args) > 0 {
		if err := parse(fs, args); err != nil {
			return err
		}
		if args = fs.Args(); len(args) > 0 {
			dirs, args = append(dirs, args[0]), args[1:]
		}
	}
	if len(dirs) != 1 {
		return usageError{"vessel follow <dir> [--talk] [--after <id>] [--last n]"}
	}
	after, err := strconv.ParseInt(cmp.Or(*afterArg, "-1"), 0, 64)
	if err != nil && !*talk {
		return usageError{fmt.Sprintf("vessel follow: --after %q is not an id", *afterArg)}
	}
	dir, _ := filepath.Abs(dirs[0])
	m, err := vessel.Read(dir)
	if err != nil {
		return err
	}
	if *talk {
		return newTalk(dir, m.VoiceFile(dir)).follow(ctx, *afterArg, *last, a.out, 300*time.Millisecond)
	}
	return follow(ctx, m.VoiceFile(dir), after, *last, a.out, 300*time.Millisecond)
}

// follow prints the voice lines of the file at path as "<id> <line>", from after the line
// at id after (when >= 0), else from the last n messages (0: all), then each new one as it is
// written, until ctx ends or w fails.
func follow(ctx context.Context, path string, after int64, last int, w io.Writer, every time.Duration) error {
	b, _ := os.ReadFile(path)
	var pos int64
	switch {
	case after >= 0 && after < int64(len(b)):
		if i := bytes.IndexByte(b[after:], '\n'); i >= 0 {
			pos = after + int64(i) + 1
		} else {
			pos = after
		}
	case after >= 0: // past its end: the file was replaced
	case last > 0:
		pos = lastMessages(b, last)
	}
	bw := bufio.NewWriter(w)
	for {
		f, err := os.Open(path)
		if err == nil {
			if st, _ := f.Stat(); st != nil && st.Size() < pos {
				pos = 0 // replaced
			}
			_, _ = f.Seek(pos, io.SeekStart)
			chunk, _ := io.ReadAll(f)
			f.Close()
			end := bytes.LastIndexByte(chunk, '\n') + 1
			for off := 0; off < end; {
				n := bytes.IndexByte(chunk[off:end], '\n')
				l := strings.TrimRight(string(chunk[off:off+n]), "\r")
				if _, ok := msg.ParseVoice(l); ok {
					fmt.Fprintf(bw, "%d %s\n", pos+int64(off), l)
				}
				off += n + 1
			}
			pos += int64(end)
			if err := bw.Flush(); err != nil {
				return nil // the reader went away
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// lastMessages is where the last n lines that are not words pieces begin in b.
func lastMessages(b []byte, n int) int64 {
	end := len(b)
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		end = i
	}
	for i := end; i > 0; {
		j := bytes.LastIndexByte(b[:i], '\n')
		if v, ok := msg.ParseVoice(string(b[j+1 : i])); ok && v.Kind != msg.Words {
			if n--; n == 0 {
				return int64(j + 1)
			}
		}
		i = j
		if i < 0 {
			break
		}
	}
	return 0
}

// heardPerson hears the messages a running turn takes: in a harbor turn (one with Words), the
// person's (name's) words that come mid-turn are what its lines to him answer from then on, so they
// carry his new ids (personRe, and about: its words' About), not those of the words the turn began with.
func heardPerson(t vessel.Turn, name string, about *atomic.Value) func(oar.Added) {
	return func(a oar.Added) {
		if t.Words == "" {
			return
		}
		if ids := personIDs(name, a.Text); len(ids) > 0 {
			re := reIDs(ids)
			personRe.Store(re)
			about.Store("turn · " + re)
		}
	}
}

// reIDs is "re: <id>, <id>" for an answer to the person's words with ids ("" none).
func reIDs(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return "re: " + strings.Join(ids, ", ")
}
