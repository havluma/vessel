package vessel

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
)

func TestReadSea(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	t0 := time.Now().Add(-time.Hour).Truncate(time.Second)
	line := func(f string, at time.Time, text string) {
		fh, _ := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		fh.WriteString(msg.FormatVoice(at, msg.Message{Kind: msg.Tell, Text: text}) + "\n")
		fh.Close()
	}
	texts := func(vs []msg.Voice) (s []string) {
		for _, v := range vs {
			s = append(s, v.From+":"+v.Text)
		}
		return s
	}
	line(a, t0, "old")
	files := map[string]string{"a": a, "b": b}
	cur := filepath.Join(dir, "cursor")
	c, ok := LoadCursor(cur)
	if vs, _ := ReadSea(files, c, !ok); ok || len(vs) != 0 {
		t.Fatalf("fresh: %v %v", ok, texts(vs))
	}
	line(a, t0.Add(time.Minute), "a1")
	line(b, t0.Add(2*time.Second), "b1") // a speaker new to the cursor: from its first line
	c.Save(cur)
	c, ok = LoadCursor(cur) // a restart: resume
	vs, _ := ReadSea(files, c, !ok)
	if got := texts(vs); len(got) != 2 || got[0] != "b:b1" || got[1] != "a:a1" {
		t.Fatalf("resume: %v", got)
	}
	if vs, _ = ReadSea(files, c, false); len(vs) != 0 {
		t.Fatalf("twice: %v", texts(vs))
	}
	os.WriteFile(a, nil, 0o644) // trimmed
	line(a, t0.Add(time.Minute), "a1")
	line(a, t0.Add(2*time.Minute), "a2")
	if got := texts(must(ReadSea(files, c, false))); len(got) != 1 || got[0] != "a:a2" {
		t.Fatalf("shrunk: %v", got)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
