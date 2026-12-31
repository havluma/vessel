package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// The harbor stages a skill at home; install into a repo template (repos/_all,
// repos/<repo>) reads it there; a vessel still reads its own staged.
func TestInstallSkillIntoReposFromCwd(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "harbor")
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chdir(home)
	a := &app{out: os.Stderr}
	stage := func(at, skill string) {
		_ = os.MkdirAll(filepath.Join(at, "staged", skill), 0o755)
		_ = os.WriteFile(filepath.Join(at, "staged", skill, "SKILL.md"), []byte("x"), 0o644)
	}
	for _, name := range []string{"_all", "backend"} {
		dir := filepath.Join(root, "repos", name)
		_ = os.MkdirAll(dir, 0o755)
		stage(home, "s-"+name)
		if err := a.installSkill(dir, "s-"+name); err != nil {
			t.Fatal(name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "skills", "s-"+name, "SKILL.md")); err != nil {
			t.Fatal("not installed into repos/"+name+":", err)
		}
	}
	x := filepath.Join(root, "vessels", "x")
	stage(x, "s2")
	if err := a.installSkill(x, "s2"); err != nil {
		t.Fatal("vessel x:", err)
	}
	if _, err := os.Stat(filepath.Join(x, "skills", "s2", "SKILL.md")); err != nil {
		t.Fatal("not installed into vessels/x:", err)
	}
	if _, err := os.Stat(filepath.Join(x, "staged", "s2")); err == nil {
		t.Fatal("vessels/x staged not consumed")
	}
}
