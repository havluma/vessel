package runner

// vessel wash <dir>: a deckhand that ended goes, folder and all; its report line is in its
// parent's voice already. Its end washes it by itself (end); the act is for one whose end could
// not (k85: the acts are the vessel's).

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/havluma/vessel"
)

// washCmd is `vessel wash <dir>`: anything but a deckhand that ended (no run/live.lock, its
// state made: or stuck:) is refused; so a keeper, the harbor and a living vessel stay.
func (a *app) washCmd(args []string) error {
	dir, err := a.oneDir("wash", args)
	if err != nil {
		return err
	}
	m, _ := vessel.Read(dir)
	_, state, _ := strings.Cut(vessel.State(dir), " ") // after its time
	switch {
	case m.Kind != DeckhandKind:
		return fmt.Errorf("%s is not washed: not a deckhand (kind %q)", filepath.Base(dir), m.Kind)
	case exists(filepath.Join(dir, "run", LiveLock)):
		return fmt.Errorf("%s is not washed: it lives (run/%s)", filepath.Base(dir), LiveLock)
	case !strings.HasPrefix(state, "made:") && !strings.HasPrefix(state, "stuck:"):
		return fmt.Errorf("%s is not washed: it has not ended (state %q)", filepath.Base(dir), state)
	}
	return a.wash(dir)
}

// wash removes the folder dir; read-only files (git's objects on Windows) are made writable
// when the first try fails. A git work tree under dir/work with work on no remote keeps it.
func (a *app) wash(dir string) error {
	if why := unsaved(dir); why != "" {
		return fmt.Errorf("%s is not washed: %s", filepath.Base(dir), why)
	}
	a.keepAnswer(dir)
	if os.RemoveAll(dir) != nil {
		_ = filepath.WalkDir(dir, func(f string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				_ = os.Chmod(f, 0o666)
			}
			return nil
		})
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf("%s is not washed: %w", filepath.Base(dir), err)
		}
	}
	fmt.Fprintf(a.out, "%s washed\n", filepath.Base(dir))
	return nil
}

// keepAnswer copies dir/run/answer.md to <parent>/run/children/<name>.md (the parent is found as
// end does) and keeps the last 50 there; a failure is only said on a.out, the wash goes on.
func (a *app) keepAnswer(dir string) {
	name, parent := filepath.Base(dir), parentOf(dir)
	pdir := filepath.Join(filepath.Dir(dir), parent)
	if parent == "harbor" {
		pdir = a.env(HarborEnv)
	}
	b, err := os.ReadFile(filepath.Join(dir, "run", "answer.md"))
	if parent == "" || pdir == "" || err != nil {
		return
	}
	kids := filepath.Join(pdir, "run", "children")
	_ = os.Mkdir(kids, 0o755) // not its parent's folders: those must be there
	if err = os.WriteFile(filepath.Join(kids, name+".md"), b, 0o644); err != nil {
		fmt.Fprintf(a.out, "%s: its answer is not kept (%v)\n", name, err)
		return
	}
	es, _ := os.ReadDir(kids)
	mod := func(e fs.DirEntry) (t time.Time) {
		if i, err := e.Info(); err == nil {
			t = i.ModTime()
		}
		return t
	}
	slices.SortStableFunc(es, func(x, y fs.DirEntry) int { return mod(x).Compare(mod(y)) })
	for ; len(es) > 50; es = es[1:] {
		_ = os.Remove(filepath.Join(kids, es[0].Name()))
	}
}

// unsaved says why a git work tree under dir/work must stay (changes not committed, or commits
// on no remote; tidy-1 washed oneflow-2's uncommitted work); "" when none must.
func unsaved(dir string) (why string) {
	_ = filepath.WalkDir(filepath.Join(dir, "work"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() || !exists(filepath.Join(p, ".git")) {
			return nil
		}
		if out, err := memoryGit(p, "status", "--porcelain"); err != nil || out != "" {
			why = fmt.Sprintf("%s has uncommitted work (git status: %v %.80s)", p, err, out)
		} else if out, err := memoryGit(p, "log", "--branches", "--not", "--remotes", "--oneline"); err != nil || out != "" {
			why = fmt.Sprintf("%s has commits on no remote (git log: %v %.80s)", p, err, out)
		} else {
			return filepath.SkipDir // a clean work tree: what is inside is its own
		}
		return filepath.SkipAll
	})
	return why
}
