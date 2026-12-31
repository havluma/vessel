// Package open is how the outside reaches a vessel and gets an answer: its opens, each declared in
// vessel.toml as a table [open.<name>] (see FORMAT.md). The frame (Handler) serves only what is
// declared: who may enter (public, or a bearer token whose variable the manifest names), the
// declared path (a prefix; the longest wins), the limits (size, rate, time; answered calmly in
// the open's own form), one metadata record per request, and GET /healthz, which belongs to the
// host and is always open. Every other path is 404.
//
// What an open does is its kind: a name that points to code (Kind), found in a registry. The
// kinds "say" and "voice" are built in; a vessel's own program registers others ("pages", "openai") with
// Register and then calls the frame. A declared kind with no code stops the start.
package open

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// Open is one declared way in: the table [open.<Name>].
type Open struct {
	Name   string
	Kind   string // the form: the name of its code in the registry
	Public bool   // anyone may enter
	Token  string // else: the name of the environment variable that holds the bearer token
	Path   string // the prefix it owns ("": /<name>)
	Limits Limits
	// Settings are the table's other keys (string values): the kind's own settings.
	Settings map[string]string
}

// Limits are an open's limits; zero: none.
type Limits struct {
	Size int64         // the largest request body, in bytes
	Rate int           // requests per Per at most
	Per  time.Duration // the rate's period
	Time time.Duration // the most one request may take
}

// Vessel is what a kind's code gets: the vessel's folder and manifest, the oar's configuration
// (its model and credentials), the environment and its own declaration.
type Vessel struct {
	Dir      string
	Manifest vessel.Manifest
	Config   oar.Config
	Env      func(string) string
	Open     Open
}

// Kind is the code of an open's form.
type Kind struct {
	// New makes the handler of one declared open. It gets the requests below the open's path
	// (the path unchanged), already let in by the frame.
	New func(v Vessel) (http.Handler, error)
	// Limited answers a request over a limit in the kind's own form (why: "size", "rate" or
	// "time"); nil: a short plain text with 413, 429 or 503.
	Limited func(w http.ResponseWriter, r *http.Request, why string)
}

var (
	mu    sync.Mutex
	kinds = map[string]Kind{"say": Say(nil), "voice": Voice()}
)

// Register makes the kind called name known (a vessel's own program, before the frame starts);
// it replaces a kind of that name, the built in say among them.
func Register(name string, k Kind) {
	mu.Lock()
	defer mu.Unlock()
	kinds[name] = k
}

func lookup(name string) (Kind, bool) {
	mu.Lock()
	defer mu.Unlock()
	k, ok := kinds[name]
	return k, ok
}

// Kinds are the names of the known kinds, sorted.
func Kinds() []string {
	mu.Lock()
	defer mu.Unlock()
	var n []string
	for k := range kinds {
		n = append(n, k)
	}
	slices.Sort(n)
	return n
}

// Read reads the opens declared in the vessel.toml in dir, sorted by name, and checks each: a
// kind, exactly one of public and token, a path that starts with / and is not /healthz, no two
// on one path, limits that parse. The old [doors] table is refused.
func Read(dir string) ([]Open, error) {
	b, err := os.ReadFile(filepath.Join(dir, "vessel.toml"))
	if err != nil {
		return nil, fmt.Errorf("not a vessel: %w", err)
	}
	return Parse(string(b))
}

// Parse is Read of the text of a vessel.toml.
func Parse(toml string) ([]Open, error) {
	tables, err := parseTables(toml)
	if err != nil {
		return nil, err
	}
	var opens []Open
	seen := map[string]string{}
	for _, t := range tables {
		if t.name == "doors" || t.name == "window" {
			return nil, fmt.Errorf("vessel.toml: [%s] is gone; declare each way in as [open.<name>] (see FORMAT.md)", t.name)
		}
		name, ok := strings.CutPrefix(t.name, "open.")
		if !ok {
			continue
		}
		o, err := openOf(name, t.vals)
		if err != nil {
			return nil, fmt.Errorf("vessel.toml [open.%s]: %w", name, err)
		}
		if other, dup := seen[o.Path]; dup {
			return nil, fmt.Errorf("vessel.toml: [open.%s] and [open.%s] both claim the path %s", other, name, o.Path)
		}
		seen[o.Path] = name
		opens = append(opens, o)
	}
	slices.SortFunc(opens, func(a, b Open) int { return strings.Compare(a.Name, b.Name) })
	return opens, nil
}

func openOf(name string, vals map[string]value) (Open, error) {
	o := Open{Name: name, Settings: map[string]string{}}
	if name == "" || strings.ContainsAny(name, "/ ") {
		return o, errors.New("a name without / or spaces")
	}
	for k, v := range vals {
		switch k {
		case "kind":
			o.Kind = v.s
		case "token":
			o.Token = v.s
		case "public":
			if v.kind != 'b' {
				return o, errors.New("public is true or false")
			}
			o.Public = v.s == "true"
		case "path":
			o.Path = v.s
		case "limits":
			if v.kind != 't' {
				return o, errors.New(`limits is an inline table: { size = "4k", rate = "60/min", time = "90s" }`)
			}
			var err error
			if o.Limits, err = limitsOf(v.table); err != nil {
				return o, err
			}
		default:
			if v.kind == 's' {
				o.Settings[k] = v.s
			}
		}
	}
	if o.Kind == "" {
		return o, errors.New(`no kind (kind = "say", or a kind the vessel's program registers)`)
	}
	if o.Public == (o.Token != "") {
		return o, errors.New(`exactly one of public = true and token = "<ENV VAR>"`)
	}
	if o.Path == "" {
		o.Path = "/" + name
	}
	if !strings.HasPrefix(o.Path, "/") || strings.ContainsAny(o.Path, "*?{}[] ") {
		return o, fmt.Errorf("path %q: a plain prefix that starts with / (no wildcards)", o.Path)
	}
	if len(o.Path) > 1 {
		o.Path = strings.TrimSuffix(o.Path, "/")
	}
	if o.Path == "/healthz" || strings.HasPrefix(o.Path, "/healthz/") {
		return o, errors.New("/healthz belongs to the host")
	}
	return o, nil
}

func limitsOf(t map[string]string) (Limits, error) {
	var l Limits
	for k, v := range t {
		v = strings.TrimSpace(v)
		switch k {
		case "size":
			n, err := sizeOf(v)
			if err != nil {
				return l, fmt.Errorf("limits size %q: a number of bytes, or with k or m (4k)", v)
			}
			l.Size = n
		case "rate":
			n, per, ok := strings.Cut(v, "/")
			c, err := strconv.Atoi(strings.TrimSpace(n))
			d := map[string]time.Duration{"s": time.Second, "sec": time.Second, "min": time.Minute, "h": time.Hour, "hour": time.Hour, "day": 24 * time.Hour}[strings.TrimSpace(per)]
			if !ok || err != nil || c <= 0 || d == 0 {
				return l, fmt.Errorf("limits rate %q: a count per s, min, hour or day (60/min)", v)
			}
			l.Rate, l.Per = c, d
		case "time":
			d, err := time.ParseDuration(v)
			if err != nil || d <= 0 {
				return l, fmt.Errorf("limits time %q: a duration (90s)", v)
			}
			l.Time = d
		default:
			return l, fmt.Errorf("limits: unknown %q (size, rate, time)", k)
		}
	}
	return l, nil
}

func sizeOf(v string) (int64, error) {
	mult := int64(1)
	switch {
	case strings.HasSuffix(strings.ToLower(v), "k"):
		mult, v = 1<<10, v[:len(v)-1]
	case strings.HasSuffix(strings.ToLower(v), "m"):
		mult, v = 1<<20, v[:len(v)-1]
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("bad size")
	}
	return n * mult, nil
}

// value is a TOML value as far as opens need it: a string ('s'), a bool ('b', s "true" or
// "false"), a number ('n'), an inline table of plain values ('t') or anything else ('?').
type value struct {
	kind  byte
	s     string
	table map[string]string
}

type table struct {
	name string
	vals map[string]value
}

// parseTables reads the tables of a TOML text, in order, with the values opens need; a
// value it does not need (a list, a multi-line string) is kept as '?'. Keys before any table
// are in the table "".
func parseTables(text string) ([]table, error) {
	ts := []table{{vals: map[string]value{}}}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		l := strings.TrimSpace(stripComment(lines[i]))
		if l == "" {
			continue
		}
		if strings.HasPrefix(l, "[") && !strings.HasPrefix(l, "[[") {
			ts = append(ts, table{name: strings.TrimSpace(strings.Trim(l, "[]")), vals: map[string]value{}})
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		// a list over several lines: skip to its end
		if strings.HasPrefix(v, "[") {
			for depth(v) > 0 && i+1 < len(lines) {
				i++
				v += " " + strings.TrimSpace(stripComment(lines[i]))
			}
		}
		val, err := parseValue(v)
		if err != nil {
			return nil, fmt.Errorf("vessel.toml line %d: %w", i+1, err)
		}
		ts[len(ts)-1].vals[unquoteKey(strings.TrimSpace(k))] = val
	}
	return ts, nil
}

func depth(v string) int {
	d, in := 0, false
	for i := 0; i < len(v); i++ {
		switch c := v[i]; {
		case c == '\\' && in:
			i++
		case c == '"':
			in = !in
		case c == '[' && !in:
			d++
		case c == ']' && !in:
			d--
		}
	}
	return d
}

func unquoteKey(k string) string {
	if u, err := strconv.Unquote(k); err == nil {
		return u
	}
	return k
}

// stripComment drops a # comment that is not inside a string.
func stripComment(l string) string {
	in := false
	for i := 0; i < len(l); i++ {
		switch c := l[i]; {
		case c == '\\' && in:
			i++
		case c == '"':
			in = !in
		case c == '#' && !in:
			return l[:i]
		}
	}
	return l
}

func parseValue(v string) (value, error) {
	switch {
	case strings.HasPrefix(v, `"`) && !strings.HasPrefix(v, `"""`):
		s, err := strconv.Unquote(v)
		if err != nil {
			return value{}, fmt.Errorf("a string: %s", v)
		}
		return value{kind: 's', s: s}, nil
	case v == "true" || v == "false":
		return value{kind: 'b', s: v}, nil
	case strings.HasPrefix(v, "{"):
		if !strings.HasSuffix(v, "}") {
			return value{}, fmt.Errorf("an inline table on one line: %s", v)
		}
		t := map[string]string{}
		for _, part := range splitTop(strings.TrimSpace(v[1 : len(v)-1])) {
			k, pv, ok := strings.Cut(part, "=")
			if !ok {
				return value{}, fmt.Errorf("an inline table: %s", v)
			}
			pv = strings.TrimSpace(pv)
			if u, err := strconv.Unquote(pv); err == nil {
				pv = u
			}
			t[unquoteKey(strings.TrimSpace(k))] = pv
		}
		return value{kind: 't', table: t}, nil
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return value{kind: 'n', s: v}, nil
	}
	return value{kind: '?', s: v}, nil
}

// splitTop splits at commas outside strings, brackets and braces.
func splitTop(s string) []string {
	var parts []string
	d, in, start := 0, false, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && in:
			i++
		case c == '"':
			in = !in
		case (c == '[' || c == '{') && !in:
			d++
		case (c == ']' || c == '}') && !in:
			d--
		case c == ',' && !in && d == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	if strings.TrimSpace(s[start:]) != "" {
		parts = append(parts, s[start:])
	}
	return parts
}
