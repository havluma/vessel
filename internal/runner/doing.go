package runner

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/oar"
)

// doing.log in a vessel's folder shows what its turns run, one line per bash call:
// time, a tab, the whole command (never its output): as it is, or strconv.Quote'd (one line)
// when it holds a newline, CR or tab or starts with a quote. Past doingMax it is cut to its
// last doingKeep bytes, whole lines only. voice.log is not it.
const (
	doingMax  = 256 << 10
	doingKeep = 64 << 10
)

func noteDoing(dir string, e oar.Event) {
	if e.Type != oar.EventToolStart || (e.Tool != "bash" && e.Tool != "run") {
		return
	}
	var in struct{ Command string }
	_ = json.Unmarshal(e.Args, &in)
	cmd := strings.TrimSpace(in.Command)
	if strings.ContainsAny(cmd, "\n\r\t") || strings.HasPrefix(cmd, `"`) {
		cmd = strconv.Quote(cmd)
	}
	path := filepath.Join(dir, "doing.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > doingMax {
		if data, err := os.ReadFile(path); err == nil && len(data) > doingKeep {
			tail := data[len(data)-doingKeep:]
			if i := bytes.IndexByte(tail, '\n'); i >= 0 {
				tail = tail[i+1:]
			}
			_ = os.WriteFile(path, tail, 0o644)
		}
	}
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = f.WriteString(time.Now().Format(time.RFC3339) + "\t" + cmd + "\n")
		_ = f.Close()
	}
}
