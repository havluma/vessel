package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/havluma/vessel"
)

// A deckhand of the sea whose report reached its parent is washed by its end: its folder goes,
// not to the archive. vessel wash refuses a keeper, a living deckhand and one still at work.
func TestDeckhandWashed(t *testing.T) {
	root := t.TempDir()
	sea, harbor := filepath.Join(root, "vessels"), filepath.Join(root, "harbor")
	mk := func(name, kind, state string) string {
		d := filepath.Join(sea, name)
		_ = os.MkdirAll(filepath.Join(d, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "vessel.toml"), []byte("[vessel]\nname = \""+name+"\"\nkind = \""+kind+"\"\npurpose = \"a chore\"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "run", "parent"), []byte("harbor\n"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "run", "answer.md"), []byte("did it\nDONE: the chore\n"), 0o644)
		vessel.SetState(d, state)
		return d
	}
	ta := newApp(t, "")
	ta.vars[SeaEnv], ta.vars[HarborEnv] = sea, harbor
	d := mk("d", "deckhand", "made: did it")
	if err := ta.end(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if got := takeInbox(filepath.Join(harbor, "run", "inbox")); !strings.Contains(got, "Its report: DONE: the chore") {
		t.Errorf("the harbor got: %q", got)
	}
	archived, _ := os.ReadDir(filepath.Join(root, "archive", "vessels"))
	if exists(d) || len(archived) > 0 {
		t.Fatalf("not washed: folder %v, archived %d (%s)", exists(d), len(archived), ta.out.String())
	}
	keeper, working, living := mk("k", "keeper", "made: kept"), mk("w", "deckhand", "turn: a chore"), mk("l", "deckhand", "made: did it")
	_ = os.WriteFile(filepath.Join(living, "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644)
	for _, dir := range []string{keeper, working, living} {
		if err := ta.washCmd([]string{dir}); err == nil || !exists(filepath.Join(dir, "vessel.toml")) {
			t.Errorf("%s washed (%v)", dir, err)
		}
	}
	done := mk("e", "deckhand", "stuck: no token")
	if err := ta.washCmd([]string{done}); err != nil || exists(done) {
		t.Errorf("an ended deckhand is not washed: %v", err)
	}
}

// A finished deckhand whose work tree holds work on no remote (uncommitted, or commits not
// pushed) is not washed, by its end nor by vessel wash; one with clean work trees is.
func TestDirtyDeckhandKept(t *testing.T) {
	root := t.TempDir()
	sea, harbor := filepath.Join(root, "vessels"), filepath.Join(root, "harbor")
	git := func(dir string, args ...string) {
		if out, err := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	origin := filepath.Join(root, "origin")
	_ = os.MkdirAll(origin, 0o755)
	git(origin, "init", "-q")
	git(origin, "commit", "-q", "--allow-empty", "-m", "base")
	mk := func(name string) (string, string) {
		d := filepath.Join(sea, name)
		_ = os.MkdirAll(filepath.Join(d, "run"), 0o755)
		_ = os.MkdirAll(filepath.Join(d, "work"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "vessel.toml"), []byte("[vessel]\nname = \""+name+"\"\nkind = \"deckhand\"\npurpose = \"a chore\"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "run", "parent"), []byte("harbor\n"), 0o644)
		_ = os.WriteFile(filepath.Join(d, "run", "answer.md"), []byte("did it\nDONE: the chore\n"), 0o644)
		vessel.SetState(d, "made: did it")
		git(filepath.Join(d, "work"), "clone", "-q", origin, "repo")
		return d, filepath.Join(d, "work", "repo")
	}
	ta := newApp(t, "")
	ta.vars[SeaEnv], ta.vars[HarborEnv] = sea, harbor
	dirty, repo := mk("dirty")
	_ = os.WriteFile(filepath.Join(repo, "new.txt"), []byte("work\n"), 0o644)
	if err := ta.end(context.Background(), dirty); err == nil || !strings.Contains(err.Error(), "uncommitted") || !exists(filepath.Join(dirty, "vessel.toml")) {
		t.Errorf("a dirty deckhand washed by its end: %v", err)
	}
	git(repo, "add", "new.txt")
	git(repo, "commit", "-q", "-m", "work")
	if err := ta.washCmd([]string{dirty}); err == nil || !strings.Contains(err.Error(), "no remote") || !exists(repo) {
		t.Errorf("a deckhand with unpushed commits washed: %v", err)
	}
	clean, _ := mk("clean")
	if err := ta.end(context.Background(), clean); err != nil || exists(clean) {
		t.Errorf("a clean deckhand not washed: %v (%s)", err, ta.out.String())
	}
}

// A washed deckhand's full report is kept in its parent's run/children/<name>.md.
func TestWashKeepsAnswer(t *testing.T) {
	sea := filepath.Join(t.TempDir(), "vessels")
	mk := func(name, parent string) string {
		d := filepath.Join(sea, name)
		_ = os.MkdirAll(filepath.Join(d, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(d, "vessel.toml"), []byte("[vessel]\nname = \""+name+"\"\nkind = \"deckhand\"\npurpose = \"a chore\"\n"), 0o644)
		if parent != "" {
			_ = os.WriteFile(filepath.Join(d, "run", "parent"), []byte(parent+"\n"), 0o644)
		}
		return d
	}
	mk("boss", "")
	d, full := mk("find-1", "boss"), "the whole list\n- a\n- b\nDONE: listed\n"
	_ = os.WriteFile(filepath.Join(d, "run", "answer.md"), []byte(full), 0o644)
	ta := newApp(t, "")
	ta.vars[SeaEnv] = sea
	if err := ta.wash(d); err != nil || exists(d) {
		t.Fatalf("not washed: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(sea, "boss", "run", "children", "find-1.md")); string(got) != full {
		t.Errorf("the parent kept %q", got)
	}
}
