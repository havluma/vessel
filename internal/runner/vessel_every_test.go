package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/vessel"
)

// [every]: the config parses (sorted, 1m at least) and a command is due one interval after its last run.
func TestEvery(t *testing.T) {
	dir := t.TempDir()
	toml := "[vessel]\nname = \"v\"\npurpose = \"p\"\n[allowed]\ncommands = [\"date\"]\n[every]\ntrim = { run = \"date\", every = \"1h\" }\nfriendcare = { run = \"date\", every = \"30m\" }\n"
	put := func(s string) { _ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(s), 0o644) }
	put(toml)
	m, err := vessel.Read(dir)
	if err != nil || len(m.Every) != 2 || m.Every[0].Name != "friendcare" || m.Every[0].Run != "date" || m.Every[0].Every != 30*time.Minute || m.Every[1].Every != time.Hour {
		t.Fatalf("every did not parse: %+v %v", m.Every, err)
	}
	put(strings.Replace(toml, "30m", "30s", 1))
	if _, err := vessel.Read(dir); err == nil {
		t.Fatal("every under a minute was taken")
	}
	put(toml)
	now := time.Now()
	if everyDue(now, now.Add(29*time.Minute), 30*time.Minute) || !everyDue(now, now.Add(30*time.Minute), 30*time.Minute) {
		t.Fatal("due is not one interval after the last run")
	}
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	ta := newApp(t, "")
	logf := filepath.Join(dir, "run", "every-friendcare.log")
	if next := ta.runEvery(dir, now); !next.Equal(now.Add(30 * time.Minute)) {
		t.Fatalf("the next look is wrong: %v", next)
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("it ran at the start")
	}
	ta.runEvery(dir, now.Add(10*time.Minute)) // not yet
	ta.runEvery(dir, now.Add(31*time.Minute))
	if b, _ := os.ReadFile(logf); strings.Count(string(b), "--- ") != 1 {
		t.Fatalf("log after one due run: %q", b)
	}
}
