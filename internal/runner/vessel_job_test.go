package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// The job command runs a job; its result becomes news in the vessel's inbox only when it went
// on away from the turn (the turn reports it otherwise).
func TestJobNewsOnlyAway(t *testing.T) {
	for _, away := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "harbor")
		_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
		jd := filepath.Join(dir, "run", "jobs", "0101-bash-x")
		_ = os.MkdirAll(jd, 0o755)
		b, _ := json.Marshal(oar.Job{ID: "0101-bash-x", Tool: "bash", About: "make all", Argv: []string{os.Args[0], "-test.run=^$"}, Dir: dir})
		_ = os.WriteFile(filepath.Join(jd, "job.json"), b, 0o644)
		if away {
			_ = os.WriteFile(filepath.Join(jd, "claim"), []byte("away"), 0o644)
		}
		ta := newApp(t, "")
		if code := ta.main(context.Background(), []string{"job", jd}); code != 0 {
			t.Fatalf("job: %d %s", code, ta.err.String())
		}
		news := takeInbox(filepath.Join(dir, "run", "inbox"))
		if !away && news != "" {
			t.Fatalf("news of a job the turn reports: %q", news)
		}
		if away && (!strings.HasPrefix(news, "[job 0101-bash-x done] make all\n") || !strings.Contains(news, "PASS")) {
			t.Fatalf("news: %q", news)
		}
	}
}

// The harbor's turn lets long bash calls go away as jobs run by this binary's job command.
func TestHarborTurnJobs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n[allowed]\nacts = [\"answer\"]\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{says("")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), "captain: hi")
	ta.ownTurn(context.Background(), dir)
	tu, err := vessel.ReadTurn(filepath.Join(dir, "run", "turn"))
	if err != nil || tu.Jobs == nil {
		t.Fatalf("no jobs in the harbor's turn: %v", err)
	}
	if tu.Jobs.Dir != filepath.Join(dir, "run", "jobs") || tu.Jobs.After != 15*time.Second || len(tu.Jobs.Runner) != 2 || !filepath.IsAbs(tu.Jobs.Runner[0]) || tu.Jobs.Runner[1] != "job" {
		t.Fatalf("jobs: %+v", *tu.Jobs)
	}
}
