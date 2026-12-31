package runner

import (
	"cmp"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// The cost line sums the usage events of a conversation, and says nothing without them.
func TestCostLine(t *testing.T) {
	run := t.TempDir()
	if got := costLine("d", run); got != "" {
		t.Fatalf("no conversation: %q", got)
	}
	conv := `{"ev":"user","text":"{\"ev\":\"usage\"}"}` + "\n" +
		`{"ev":"usage","in":4,"out":191,"cache_write":10300,"cost":0.25}` + "\n" +
		`{"ev":"usage","in":2,"out":9,"cache_read":10300,"cache_write":1,"cost":0.125}` + "\n"
	_ = os.WriteFile(filepath.Join(run, "conversation.jsonl"), []byte(conv), 0o644)
	if got, want := costLine("d", run), "d cost $0.3750 (in 6 out 200 cache_write 10301 cache_read 10300)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A deckhand: its turn keeps the conversation and its guard; with no wait open it ends; its end's
// turn goes on in the same conversation and its report line and learned lines go to $VESSEL_HARBOR.
func TestDeckhandTurnAndEnd(t *testing.T) {
	sea := t.TempDir()
	dir, work, harbor := filepath.Join(sea, "d", "vessel"), filepath.Join(sea, "d", "work"), filepath.Join(sea, "d")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(work, 0o755)
	toml := "[vessel]\nname = \"d\"\nkind = \"deckhand\"\npurpose = \"a chore\"\nwork = " + strconvQ(work) +
		"\n[needs]\nlimit = 600\nmax_tokens = 1000\n[allowed]\nfiles = { write = [" + strconvQ(work) + "], trusted = [\"maren\"] }\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "PURPOSE.md"), []byte("You are a deckhand."), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "run", "parent"), []byte("harbor\n"), 0o644)
	m, err := vessel.Read(dir)
	if err != nil || m.Kind != DeckhandKind || m.Limit != 600 || m.MaxTokens != 1000 || m.Trusted[0] != "maren" {
		t.Fatalf("manifest: %+v %v", m, err)
	}
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[HarborEnv] = harbor
	ta.client = &fakeModel{steps: []oar.Response{says("step one\nDONE: all merged"), says("Use a smaller clone.")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "merge the PRs")
	ta.ownTurn(context.Background(), dir)
	if !exists(filepath.Join(dir, "run", EndMark)) || deckhandReport(filepath.Join(dir, "run")) != "DONE: all merged" {
		t.Fatalf("after its turn: end %v, report %q", exists(filepath.Join(dir, "run", EndMark)), deckhandReport(filepath.Join(dir, "run")))
	}
	if err := ta.end(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	req := ta.client.(*fakeModel).reqs
	if b, _ := json.Marshal(req[1].Messages); !strings.Contains(string(b), "merge the PRs") {
		t.Errorf("the end turn has not the chore: %s", b)
	}
	got := takeInbox(filepath.Join(harbor, "run", "inbox"))
	if !strings.Contains(got, "Its report: DONE: all merged") || !strings.Contains(got, "Use a smaller clone.") {
		t.Errorf("the harbor got: %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "run", "learned.md")); string(b) != "Use a smaller clone." {
		t.Errorf("learned.md: %q", b)
	}
	// a turn at its limit is stuck with its why
	deckhandAfter(dir, "half", limitError{"stopped after 1000 tokens"})
	if r := deckhandReport(filepath.Join(dir, "run")); r != "STUCK: limit: stopped after 1000 tokens" {
		t.Errorf("limit report: %q", r)
	}
}

func strconvQ(s string) string { b, _ := json.Marshal(s); return string(b) }

// A deckhand has a say tool whose recipient is its parent when it names none, and the kind is tell when none.
func TestDeckhandSaysToParent(t *testing.T) {
	sea := t.TempDir()
	dir, work, boss := filepath.Join(sea, "dh"), filepath.Join(sea, "work"), filepath.Join(sea, "boss")
	for _, d := range []string{filepath.Join(dir, "run"), work, filepath.Join(boss, "run")} {
		_ = os.MkdirAll(d, 0o755)
	}
	toml := "[vessel]\nname = \"dh\"\nkind = \"deckhand\"\npurpose = \"a chore\"\nwork = " + strconvQ(work) + "\n[allowed]\nfiles = { write = [" + strconvQ(work) + "] }\n"
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "PURPOSE.md"), []byte("You are a deckhand."), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "run", "parent"), []byte("boss\n"), 0o644)
	_ = os.WriteFile(filepath.Join(boss, "PURPOSE.md"), []byte("p"), 0o644)
	_ = os.WriteFile(filepath.Join(boss, "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: say starts nothing
	m, err := vessel.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	fm := &fakeModel{steps: []oar.Response{calls("c1", "say", map[string]string{"text": "found X"}), says("DONE: told")}}
	ta.client = fm
	if _, err := ta.fullTurn(context.Background(), dir, m, "go"); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range fm.reqs[0].Tools {
		names = append(names, d.Name)
	}
	if !slices.Contains(names, "say") {
		t.Fatalf("a deckhand's tools %v lack say", names)
	}
	if got := takeInbox(filepath.Join(boss, "run", "inbox")); !strings.Contains(got, "found X") {
		t.Errorf("the parent's inbox: %q", got)
	}
}

// A child staged without [needs] max_tokens gets $VESSEL_MAX_TOKENS (maren's chore_max_tokens),
// one without a model the default family (sonnet: its newest model); its own ones stay.
func TestSpawnStampsMaxTokens(t *testing.T) {
	ta := newApp(t, "")
	ta.vars[MaxTokensEnv] = "20000000"
	for _, c := range []struct {
		toml, model string
		want        int
	}{
		{"[vessel]\nname = \"d\"\nkind = \"deckhand\"\npurpose = \"p\"\n\n[needs]\nmodel = \"m\"\n", "m", 20000000},
		{"[vessel]\r\nname = \"d\"\r\npurpose = \"p\"\r\n", "sonnet", 20000000},
		{"[vessel]\nname = \"d\"\npurpose = \"p\"\n\n[needs]\nmax_tokens = 500000\n", "sonnet", 500000},
	} {
		staged := t.TempDir()
		_ = os.WriteFile(filepath.Join(staged, "vessel.toml"), []byte(c.toml), 0o644)
		m, err := vessel.Read(staged)
		if err == nil {
			err = ta.stampNeeds(staged, m)
		}
		if m, _ = vessel.Read(staged); err != nil || m.MaxTokens != c.want || m.Name != "d" || m.Model != c.model {
			t.Errorf("%q: max_tokens %d, model %q, name %q, %v; want %d, %q", c.toml, m.MaxTokens, m.Model, m.Name, err, c.want, c.model)
		}
		if c.model == "sonnet" && vessel.ModelOf(m, "") != oar.Families["sonnet"].ID {
			t.Errorf("a stamped sonnet turns on %q", vessel.ModelOf(m, ""))
		}
	}
}

// vessel spawn makes the staged folder the vessel, a child of its parent.
func TestSpawnRefusesNoVessel(t *testing.T) {
	ta := newApp(t, "")
	staged := t.TempDir()
	if code := ta.main(context.Background(), []string{"spawn", staged, filepath.Join(t.TempDir(), "x"), "--parent", "harbor"}); code != 1 {
		t.Errorf("a staged folder that is no vessel: %d", code)
	}
	_ = os.WriteFile(filepath.Join(staged, "PURPOSE.md"), []byte("a chore"), 0o644)
	if code := ta.main(context.Background(), []string{"spawn", staged, t.TempDir(), "--parent", "harbor"}); code != 1 || !strings.Contains(ta.err.String(), "there already") {
		t.Errorf("into a folder that is there: %d %s", code, ta.err.String())
	}
}

// A spawned child with an empty inbox gets its purpose as a first message (else it idles until its
// parent speaks); a message already staged is left alone.
func TestSpawnFirstMessage(t *testing.T) {
	for _, staged := range []string{"", "kept"} {
		ta := newApp(t, "")
		src, dir := filepath.Join(t.TempDir(), "s"), filepath.Join(t.TempDir(), "c")
		inbox := filepath.Join(src, "run", "inbox")
		_ = os.MkdirAll(inbox, 0o755)
		_ = os.WriteFile(filepath.Join(src, "vessel.toml"), []byte("[vessel]\nname = \"c\"\npurpose = \"do the thing\"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(src, "run", LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // lives: no process starts
		if staged != "" {
			_ = os.WriteFile(filepath.Join(inbox, "1.md"), []byte(staged), 0o644)
		}
		if code := ta.main(context.Background(), []string{"spawn", src, dir, "--parent", "p"}); code != 0 {
			t.Fatalf("spawn: %d %s", code, ta.err.String())
		}
		files, _ := filepath.Glob(filepath.Join(dir, "run", "inbox", "*.md"))
		b := []byte{}
		if len(files) > 0 {
			b, _ = os.ReadFile(files[0])
		}
		if want := cmp.Or(staged, "do the thing"); len(files) != 1 || strings.TrimSpace(string(b)) != want {
			t.Errorf("staged %q: inbox %v holds %q, want one message %q", staged, files, b, want)
		}
	}
}
