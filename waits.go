package vessel

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Wait is one of a vessel's waits (<dir>/run/waits.json, set with vessel wake): a time, a
// command whose output changes (looked at each minute), or a child that ends; with Until beside,
// whichever comes first. One with Met (an older writer's) was over already.
type Wait struct {
	ID     int       `json:"id"`
	Until  time.Time `json:"until,omitzero"`
	Cmd    string    `json:"cmd,omitempty"`
	Out    *string   `json:"out,omitempty"` // Cmd's last output (nil: not run yet)
	Last   time.Time `json:"last,omitzero"` // when Cmd ran last
	Child  string    `json:"child,omitempty"`
	Then   string    `json:"then,omitempty"` // the message; "" says only what happened
	Line   string    `json:"line,omitempty"` // the score step id it holds (notes/score.md "#l6"); "" holds none
	By     string    `json:"by,omitempty"`
	Person string    `json:"person,omitempty"` // the id of the person's words a sibling (Sib) that holds the voice should answer by Until
	Sib    string    `json:"sib,omitempty"`
	Added  time.Time `json:"added"`
	Met    time.Time `json:"met,omitzero"`
}

// UnmarshalJSON reads a wait; an older writer's key "erik" (Person's legacy name) still fills Person.
func (w *Wait) UnmarshalJSON(b []byte) error {
	type plain Wait // no methods: no recursion
	var v struct {
		plain
		Legacy string `json:"erik"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*w = Wait(v.plain)
	if w.Person == "" {
		w.Person = v.Legacy
	}
	return nil
}

// Waits are the open waits of the vessel in dir.
func Waits(dir string) (ws []Wait) {
	b, _ := os.ReadFile(filepath.Join(dir, "run", "waits.json"))
	_ = json.Unmarshal(b, &ws)
	return slices.DeleteFunc(ws, func(w Wait) bool { return !w.Met.IsZero() })
}

// ChangeWaits changes the open waits of dir (no lock: live changes them only between turns).
func ChangeWaits(dir string, change func([]Wait) []Wait) error {
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	return writeJSON(filepath.Join(dir, "run", "waits.json"), append([]Wait{}, change(Waits(dir))...))
}

// AddWait keeps a new wait in dir and gives it its number.
func AddWait(dir string, w Wait) (Wait, error) {
	err := ChangeWaits(dir, func(ws []Wait) []Wait {
		for _, o := range ws {
			w.ID = max(w.ID, o.ID)
		}
		w.ID, w.Added = w.ID+1, time.Now()
		return append(ws, w)
	})
	return w, err
}

// Words say what w waits for: "`gh pr view 3` changes or Mon 15:04".
func (w Wait) Words() string {
	var s []string
	if w.Cmd != "" {
		s = append(s, "`"+w.Cmd+"` changes")
	}
	if w.Child != "" {
		s = append(s, w.Child+" ends")
	}
	if !w.Until.IsZero() {
		s = append(s, w.Until.Format("Mon 15:04"))
	}
	return strings.Join(s, " or ")
}

// Message is what the vessel gets when w is over because of why.
func (w Wait) Message(why string) string {
	return strings.TrimSpace(fmt.Sprintf("[wake %d] The wait is over: %s. %s", w.ID, why, w.Then))
}

// ParseTime reads a time from now: 2h, 90m, or 17:00 (today, or tomorrow when passed).
func ParseTime(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(d), nil
	}
	t, err := time.ParseInLocation("15:04", s, now.Location())
	if at := time.Date(now.Year(), now.Month(), now.Day(), t.Hour(), t.Minute(), 0, 0, now.Location()); err == nil {
		return map[bool]time.Time{true: at, false: at.AddDate(0, 0, 1)}[at.After(now)], nil
	}
	return t, fmt.Errorf("say how long (2h, 90m) or a time (17:00), not %q", s)
}
