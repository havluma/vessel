package vessel

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"time"

	"github.com/havluma/carrier/msg"
)

// Mark is where a reader of the sea is in one voice file: the bytes read and the time of the
// last line read.
type Mark struct {
	Off  int64     `json:"off"`
	Last time.Time `json:"last"`
}

// Cursor is where a reader of the sea is, by speaker. It is kept in a file as JSON.
type Cursor map[string]Mark

// LoadCursor reads the cursor kept at path; ok is false when there is none yet.
func LoadCursor(path string) (c Cursor, ok bool) {
	c = Cursor{}
	b, err := os.ReadFile(path)
	_ = json.Unmarshal(b, &c)
	return c, err == nil
}

// Save keeps the cursor at path.
func (c Cursor) Save(path string) error {
	b, err := json.Marshal(c)
	if err == nil {
		err = os.WriteFile(path, b, 0o644)
	}
	return err
}

// ReadSea reads the sea: the whole lines said in the voice files (by speaker) after the
// cursor, oldest first, each From its speaker when it names none, and moves the cursor past
// them. A speaker new to the cursor is read from its first line; fresh: every file is read
// from its end (a new reader hears from now on). A file that shrank was trimmed or replaced:
// it is read again, past the last line read. Nothing is lost, nothing given twice.
func ReadSea(files map[string]string, c Cursor, fresh bool) ([]msg.Voice, error) {
	var out []msg.Voice
	for name, f := range files {
		mk := c[name]
		st, err := os.Stat(f)
		if err != nil || fresh {
			if err == nil {
				c[name] = Mark{Off: st.Size(), Last: time.Now()}
			}
			continue
		}
		shrunk := st.Size() < mk.Off
		lines, next, err := msg.ReadVoice(f, mk.Off)
		if err != nil {
			return nil, err
		}
		for _, v := range lines {
			if shrunk && !v.Time.After(mk.Last) {
				continue
			}
			mk.Last = v.Time
			v.From = cmp.Or(v.From, name)
			out = append(out, v)
		}
		mk.Off = next
		c[name] = mk
	}
	slices.SortStableFunc(out, func(x, y msg.Voice) int { return x.Time.Compare(y.Time) })
	return out, nil
}
