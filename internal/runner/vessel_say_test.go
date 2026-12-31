package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

func TestSayRule(t *testing.T) {
	ta := newApp(t, "")
	sea := t.TempDir()
	for name, parent := range map[string]string{"a": "", "b": "", "ac": "a", "bc": "b"} {
		_ = os.MkdirAll(filepath.Join(sea, name, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(sea, name, "PURPOSE.md"), []byte("p"), 0o644)
		if parent != "" {
			_ = os.WriteFile(filepath.Join(sea, name, "run", "parent"), []byte(parent), 0o644)
		}
	}
	for _, c := range []struct{ from, to, want string }{
		{"a", "captain", "only the harbor"},
		{"ac", "captain", "only the harbor"},
		{"ac", "bc", "a child speaks to its parent only"},
		{"ac", "b", "a child speaks to its parent only"},
		{"a", "bc", "is a child of b"},
		{"a", "nobody", "no vessel"},
		{"a", "harbor", "no harbor here"},
	} {
		if _, err := ta.say(filepath.Join(sea, c.from), c.to, "ask", "hi"); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s → %s: %v, want %q", c.from, c.to, err, c.want)
		}
	}
	ta.vars[HopEnv] = "1"
	if _, err := ta.say(filepath.Join(sea, "a"), "b", "tell", "hi"); err == nil || !strings.Contains(err.Error(), "hop 2") {
		t.Errorf("hop: %v", err)
	}
	ta.vars[HopEnv], ta.vars[HarborEnv] = "", filepath.Join(sea, "h")
	if _, err := ta.say(filepath.Join(sea, "ac"), "harbor", "tell", "hi"); err == nil {
		t.Error("a child of a said to the harbor")
	}
	if out, err := ta.say(filepath.Join(sea, "a"), "harbor", "ripple", "hi"); err != nil || oldest(filepath.Join(sea, "h", "run", "inbox")) == "" {
		t.Errorf("keeper → harbor: %q %v", out, err)
	}
}

func TestSayHarborDashName(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	if _, err := newApp(t, "").say(dir, "harbor-laptop", "tell", "hi"); err != nil {
		t.Fatal(err)
	}
	if v, _, _ := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0); len(v) != 1 || v[0].To != "harbor-laptop" { // a voice line writes "·" as "-"
		t.Errorf("voice %+v, want one line to harbor-laptop", v)
	}
}

func TestSayDeckhandToChildParent(t *testing.T) {
	sea := t.TempDir()
	for name, parent := range map[string]string{"a": "", "ac": "a", "acd": "ac"} {
		_ = os.MkdirAll(filepath.Join(sea, name, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(sea, name, "PURPOSE.md"), []byte("p"), 0o644)
		if parent != "" {
			_ = os.WriteFile(filepath.Join(sea, name, "run", "parent"), []byte(parent), 0o644)
		}
	}
	_ = os.WriteFile(filepath.Join(sea, "ac", "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: say starts nothing
	if out, err := newApp(t, "").say(filepath.Join(sea, "acd"), "ac", "done", "hi"); err != nil || oldest(filepath.Join(sea, "ac", "run", "inbox")) == "" {
		t.Errorf("deckhand → its parent: %q %v", out, err)
	}
}

// A say of kind done drops the sayer's own waits (not those for its children); a harbor keeps its waits.
func TestSayDoneDropsOwnWaits(t *testing.T) {
	sea := t.TempDir()
	for name, parent := range map[string]string{"a": "", "ac": "a", "acd": "ac"} {
		_ = os.MkdirAll(filepath.Join(sea, name, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(sea, name, "PURPOSE.md"), []byte("p"), 0o644)
		if parent != "" {
			_ = os.WriteFile(filepath.Join(sea, name, "run", "parent"), []byte(parent), 0o644)
		}
	}
	_ = os.WriteFile(filepath.Join(sea, "a", "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: say starts nothing
	ac := filepath.Join(sea, "ac")
	_, _ = vessel.AddWait(ac, vessel.Wait{Until: time.Now().Add(time.Hour), Then: "look again"})
	_, _ = vessel.AddWait(ac, vessel.Wait{Child: "acd"})
	if _, err := newApp(t, "").say(ac, "a", "tell", "hi"); err != nil || len(vessel.Waits(ac)) != 2 {
		t.Fatalf("a tell dropped waits: %v %+v", err, vessel.Waits(ac))
	}
	if _, err := newApp(t, "").say(ac, "a", "done", "all done"); err != nil {
		t.Fatal(err)
	}
	if ws := vessel.Waits(ac); len(ws) != 1 || ws[0].Child != "acd" {
		t.Fatalf("after say done the waits are %+v, want only the child's", ws)
	}
	h := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(h, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(h, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_, _ = vessel.AddWait(h, vessel.Wait{Until: time.Now().Add(time.Hour), Then: "look again"})
	if _, err := newApp(t, "").say(h, "harbor-laptop", "done", "hi"); err != nil || len(vessel.Waits(h)) != 1 {
		t.Fatalf("a harbor's say done dropped its waits: %v %+v", err, vessel.Waits(h))
	}
}
