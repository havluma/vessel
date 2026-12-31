package runner

// vessel install: the parent's act, a staged folder or skill into its own folder or a child's.

import (
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
)

func (a *app) installCmd(args []string) error {
	f := a.flags("install")
	skill := f.Bool("skill", false, "take <dir>/staged/<skill>/SKILL.md into its skills/ (no skill: list what is staged)")
	err := parse(f, args)
	dir, _ := filepath.Abs(f.Arg(0))
	if err = cmp.Or(err, a.mayInstall(dir)); err != nil || f.NArg() < 1 || f.NArg() > 2 || (!*skill && f.NArg() != 2) {
		return cmp.Or(err, error(usageError{"vessel install <parent-dir> <staged-dir> | --skill <dir> [<skill>]"}))
	} else if !*skill {
		return a.installDir(dir, f.Arg(1))
	} else if f.NArg() == 2 {
		return a.installSkill(dir, f.Arg(1))
	}
	l, _ := filepath.Glob(filepath.Join(dir, "staged", "*", "SKILL.md"))
	fmt.Fprintln(a.out, strings.Join(l, "\n"))
	return nil
}

// mayInstall: dir itself or its parent ($VESSEL_NAME; unset: at a shell); _all: the harbor only.
func (a *app) mayInstall(dir string) error {
	who, name := a.env(NameEnv), filepath.Base(dir)
	if wd, _ := os.Getwd(); name == "_all" && !isHarbor(who) && !isHarbor(filepath.Base(wd)) {
		return fmt.Errorf("refused: only the harbor installs into _all")
	} else if name != "_all" && who != "" && !isHarbor(who) && who != name && who != parentOf(dir) {
		return fmt.Errorf("refused: only %s or its parent installs into it, not %s", name, who)
	}
	return nil
}

// isHarbor: "harbor" or a place's harbor folder ("harbor-vant").
func isHarbor(s string) bool { return s == "harbor" || strings.HasPrefix(s, "harbor-") }

func parentOf(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "run", "parent"))
	return strings.TrimSpace(string(b))
}

// installSkill moves staged/<skill>/SKILL.md to skills/<skill>/ (the old one kept as .prev).
func (a *app) installSkill(dir, skill string) error {
	from := dir
	// a repo template (repos/_all, repos/<repo>): the harbor can't write into repos/*, it stages at home
	if wd, _ := os.Getwd(); filepath.Base(filepath.Dir(filepath.Clean(dir))) == "repos" {
		from = wd
		fmt.Fprintln(a.out, "install:", filepath.Base(dir), "from staged", filepath.Join(from, "staged", skill))
	}
	src, dst := filepath.Join(from, "staged", skill, "SKILL.md"), filepath.Join(dir, "skills", skill, "SKILL.md")
	if _, err := os.Stat(src); err != nil || filepath.Base(skill) != skill {
		return fmt.Errorf("%s staged no skill %q", dir, skill)
	}
	_ = os.MkdirAll(filepath.Dir(dst), 0o755)
	_ = os.Rename(dst, dst+".prev") // the old one, when there is one
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	_ = os.Remove(filepath.Dir(src)) // only when empty
	if m, err := vessel.Read(dir); err == nil {
		_ = vessel.Say(dir, m, msg.Made, "skill "+skill, "skill "+skill+" installed")
	}
	fmt.Fprintln(a.out, "installed", dst)
	return nil
}

// installDir copies staged (but run/) into parent or its child of staged's name, read next turn.
func (a *app) installDir(parent, staged string) error {
	dst := filepath.Join(filepath.Dir(parent), filepath.Base(staged))
	if dst != parent && parentOf(dst) != filepath.Base(parent) {
		return fmt.Errorf("refused: %s is neither %s nor its child", filepath.Base(dst), filepath.Base(parent))
	}
	return filepath.WalkDir(staged, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(staged, p)
		if err != nil || (d.IsDir() && rel == "run") {
			return cmp.Or(err, filepath.SkipDir)
		} else if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(p)
		if err == nil {
			fmt.Fprintln(a.out, "installed", filepath.Join(dst, rel))
			_ = os.MkdirAll(filepath.Dir(filepath.Join(dst, rel)), 0o755)
			err = os.WriteFile(filepath.Join(dst, rel), b, 0o644)
		}
		return err
	})
}
