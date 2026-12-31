package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstall(t *testing.T) {
	ta := newApp(t, "")
	sea, out := t.TempDir(), t.TempDir()
	put := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, []byte(s), 0o644)
	}
	for name, parent := range map[string]string{"a": "", "b": "", "ac": "a"} {
		put(filepath.Join(sea, name, "PURPOSE.md"), "p")
		if parent != "" {
			put(filepath.Join(sea, name, "run", "parent"), parent)
		}
	}
	run := func(who string, args ...string) error {
		ta.vars[NameEnv] = who
		return ta.installCmd(args)
	}
	// a staged skill, twice: the old one kept as .prev
	for _, v := range []string{"one", "two"} {
		put(filepath.Join(sea, "ac", "staged", "craft", "SKILL.md"), v)
		if err := run("a", "--skill", filepath.Join(sea, "ac"), "craft"); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(sea, "ac", "skills", "craft", "SKILL.md.prev")); string(b) != "one" {
		t.Errorf(".prev = %q", b)
	}
	// a staged folder into the parent's child, its run/ never
	put(filepath.Join(out, "ac", "PURPOSE.md"), "new")
	put(filepath.Join(out, "ac", "run", "parent"), "b")
	if err := run("a", filepath.Join(sea, "a"), filepath.Join(out, "ac")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(sea, "ac", "PURPOSE.md")); string(b) != "new" || parentOf(filepath.Join(sea, "ac")) != "a" {
		t.Errorf("PURPOSE.md = %q, parent %q", b, parentOf(filepath.Join(sea, "ac")))
	}
	put(filepath.Join(out, "b", "PURPOSE.md"), "x")
	all := filepath.Join(t.TempDir(), "repos", "_all") // a repo template: its skill is read from the caller's staged/
	put(filepath.Join(all, "PURPOSE.md"), "p")
	home := t.TempDir() // _all installs read the caller's own staged/
	put(filepath.Join(home, "staged", "s", "SKILL.md"), "x")
	t.Chdir(home)
	for _, c := range []struct {
		who  string
		args []string
		want string
	}{
		{"b", []string{filepath.Join(sea, "a"), filepath.Join(out, "ac")}, "only a or its parent"},
		{"b", []string{"--skill", filepath.Join(sea, "ac"), "craft"}, "only ac or its parent"},
		{"a", []string{filepath.Join(sea, "a"), filepath.Join(out, "b")}, "neither"},
		{"a", []string{"--skill", all, "s"}, "only the harbor"},
	} {
		if err := run(c.who, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s %v: %v, want %q", c.who, c.args, err, c.want)
		}
	}
	if err := run("harbor", "--skill", all, "s"); err != nil {
		t.Error(err)
	}
}
