package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

const testManifest = `# a vessel
[vessel]
name = "wick"
purpose = "keep a light"  # not "this"

[needs]
model = "anthropic:opus"
tools = { go = ">= 1.22" }

[content]
memory = "memory.md"

[allowed]
files = { read = ["**"] }
commands = [
  "df -k *",   # comment
  "du -sk *",
  "echo hi",
  "powershell -Command \"(a | b).c\"",   # a quote, a pipe and a bracket in a command: "x" ]
]
`

func testVessel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(testManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadManifest(t *testing.T) {
	m, err := vessel.Read(testVessel(t))
	if err != nil || m.Name != "wick" || m.Purpose != "keep a light" || m.Model != "anthropic:opus" || m.Memory != "memory.md" || strings.Join(m.Commands, "|") != "df -k *|du -sk *|echo hi|powershell -Command \"(a | b).c\"" {
		t.Errorf("%+v %v", m, err)
	}
	if _, err := vessel.Read(t.TempDir()); err == nil {
		t.Error("an empty folder is a vessel")
	}
	books := filepath.Join(t.TempDir(), "books")
	os.Mkdir(books, 0o755)
	os.WriteFile(filepath.Join(books, "PURPOSE.md"), []byte("# Keep a short list of books.\n\nMore.\n"), 0o644)
	if m, err := vessel.Read(books); err != nil || m.Name != "books" || m.Purpose != "Keep a short list of books." || m.Memory != "memory.md" || len(m.Acts) != 0 {
		t.Errorf("a folder with only PURPOSE.md: %+v %v", m, err)
	}
}

func TestCommandAllowed(t *testing.T) {
	cmds := []string{"df -k *", "du -sk *", "echo hi"}
	for _, ok := range []string{"df -k /", "du -sk ~/go | echo hi", "df -k / && du -sk /tmp", "echo hi"} {
		if why := vessel.CommandAllowed(cmds, ok); why != "" {
			t.Errorf("%q: %s", ok, why)
		}
	}
	for _, bad := range []string{"rm -r x", "df -k / ; rm x", "df -k / > out", "du -sk $(rm x)", "df -k `x`", "df -k /\nrm x", "du -sk x & rm y", "go env -w X=1", "echo hi there"} {
		if why := vessel.CommandAllowed(cmds, bad); why == "" {
			t.Errorf("%q allowed", bad)
		}
	}
}

// A round: the vessel may say and remember, only looks with allowed commands, and
// what it cannot do is refused.
func TestVesselRun(t *testing.T) {
	dir := testVessel(t)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{
		calls("1", "run", map[string]string{"command": "rm -r ."}),
		calls("2", "say", map[string]string{"kind": "needs", "text": "disk is\nfull"}),
		calls("3", "say", map[string]string{"kind": "sing", "text": "la"}),
		calls("4", "remember", map[string]string{"text": "2026-11-17 disk 90%"}),
		says("done"),
	}}
	if code := ta.main(context.Background(), []string{"run", dir}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	voice, _ := os.ReadFile(filepath.Join(dir, "voice.log"))
	lines := strings.Split(strings.TrimSpace(string(voice)), "\n")
	if v, ok := msg.ParseVoice(lines[0]); len(lines) != 1 || !ok || v.Kind != msg.Need || v.From != "wick" || v.Text != "disk is\nfull" {
		t.Errorf("voice.log: %q", voice)
	}
	if mem, _ := os.ReadFile(filepath.Join(dir, "memory.md")); string(mem) != "2026-11-17 disk 90%\n" {
		t.Errorf("memory.md: %q", mem)
	}
	if !strings.Contains(ta.out.String(), "done") {
		t.Errorf("answer: %q", ta.out.String())
	}
	req := ta.client.(*fakeModel).reqs
	if b, _ := json.Marshal(req[len(req)-1].Messages); !strings.Contains(string(b), "not among the commands") {
		t.Errorf("rm was not refused: %s", b)
	}
}

// Listen prints the voice lines, new format and old, said by the carrier; --since leaves out older ones.
func TestVesselListen(t *testing.T) {
	dir := testVessel(t)
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
	recent := time.Now().Add(-time.Minute)
	log := old + " needs: the first format, from before\n" + "not a voice line\n"
	if err := os.WriteFile(filepath.Join(dir, "voice.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := msg.AppendVoice(filepath.Join(dir, "voice.log"), recent, msg.Message{Kind: msg.Learned, From: "wick", Text: "one\ntwo"}); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	if code := ta.main(context.Background(), []string{"listen", dir}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	out := ta.out.String()
	for _, want := range []string{"need from wick", "the first format, from before", "learned from wick", "  one", "  two"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") || strings.Contains(out, "[learned") {
		t.Errorf("not said plainly for a pipe:\n%s", out)
	}
	ta = newApp(t, "")
	if code := ta.main(context.Background(), []string{"listen", dir, "--since", "2h"}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	if out := ta.out.String(); strings.Contains(out, "first format") || !strings.Contains(out, "learned from wick") {
		t.Errorf("--since 2h:\n%s", out)
	}
	ta = newApp(t, "")
	if code := ta.main(context.Background(), []string{"listen", dir, "--since", "1s"}); code != 0 || ta.out.Len() != 0 || !strings.Contains(ta.err.String(), "nothing new") {
		t.Errorf("nothing new: %d %q %q", code, ta.out.String(), ta.err.String())
	}
	if code := ta.main(context.Background(), []string{"listen", dir, "--since", "tomorrow"}); code == 0 {
		t.Error("a bad --since was taken")
	}
	if _, err := parseSince("2026-11-18", time.Now()); err != nil {
		t.Error(err)
	}
}

// slowModel never answers: it waits until the round's time is up.
type slowModel struct{}

func (slowModel) Stream(ctx context.Context, _ oar.Request, _ func(oar.Delta)) (oar.Response, error) {
	<-ctx.Done()
	return oar.Response{}, ctx.Err()
}

// A round that does not finish ends within its time limit, with an error that says so.
func TestVesselRunTimeLimit(t *testing.T) {
	dir := testVessel(t)
	ta := newApp(t, "")
	ta.login(t)
	ta.client = slowModel{}
	start := time.Now()
	code := ta.main(context.Background(), []string{"run", "--timeout", "300ms", dir})
	if code == 0 || time.Since(start) > 10*time.Second || !strings.Contains(ta.err.String(), "time limit of 300ms") {
		t.Fatalf("code %d after %s: %s", code, time.Since(start), ta.err.String())
	}
}

// [content] skills names more folders of skills (relative to the vessel, or absolute); the
// vessel's own skills/ comes first and wins a name found twice.
func TestVesselSkillsFolders(t *testing.T) {
	dir, shared := t.TempDir(), t.TempDir()
	for _, f := range []string{"skills/own", "skills/both", "rel/more", filepath.Join(shared, "shared"), filepath.Join(shared, "both")} {
		if !filepath.IsAbs(f) {
			f = filepath.Join(dir, f)
		}
		os.MkdirAll(f, 0o755)
		os.WriteFile(filepath.Join(f, "SKILL.md"), []byte("---\nname: x\ndescription: y\n---\n"), 0o644)
	}
	manifest := "[vessel]\nname = \"k\"\npurpose = \"p\"\n[content]\nskills = [\"rel\", " + strconv.Quote(filepath.ToSlash(shared)) + "]\n"
	os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(manifest), 0o644)
	m, err := vessel.Read(dir)
	if err != nil || len(m.Skills) != 2 {
		t.Fatalf("%+v %v", m, err)
	}
	ta := newApp(t, "")
	ta.login(t)
	cfg, err := ta.vesselConfig(dir, m, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range cfg.Skills {
		rel, _ := filepath.Rel(dir, s)
		if strings.HasPrefix(rel, "..") {
			rel = "shared:" + filepath.Base(s)
		}
		got = append(got, filepath.ToSlash(rel))
	}
	if strings.Join(got, "|") != "skills/both|skills/own|rel/more|shared:shared" {
		t.Errorf("skills: %v", got)
	}
}

// [[mcp]] tables name MCP servers (headers: header -> the NAME of an env var, never a value);
// vesselConfig gives them to the oar as cfg.MCP.
func TestVesselMCPConfig(t *testing.T) {
	dir := t.TempDir()
	manifest := `[vessel]
name = "k"
purpose = "p"

[[mcp]]
name = "app"
url = "https://example.invalid/api/v1/help/mcp"
allow = ["products"]
headers = { "X-Tools-Key" = "APP_TOOLS_KEY" }
`
	os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(manifest), 0o644)
	m, err := vessel.Read(dir)
	if err != nil || m.Name != "k" {
		t.Fatalf("%+v %v", m, err)
	}
	ta := newApp(t, "")
	ta.login(t)
	cfg, err := ta.vesselConfig(dir, m, "")
	if err != nil {
		t.Fatal(err)
	}
	want := []oar.MCPServer{{Name: "app", URL: "https://example.invalid/api/v1/help/mcp",
		Headers: map[string]string{"X-Tools-Key": "APP_TOOLS_KEY"}, Allow: []string{"products"}}}
	g, _ := json.Marshal(cfg.MCP)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("cfg.MCP:\n got %s\nwant %s", g, w)
	}
}

// An [[mcp]] header's env var is for the oar's MCP client only: the env the bash and live
// tools get (cfg.Env, as vessel.go hands it to oar.Tools) never holds it.
func TestVesselMCPHeaderEnvHidden(t *testing.T) {
	dir := t.TempDir()
	manifest := `[vessel]
name = "k"
purpose = "p"

[[mcp]]
name = "app"
url = "https://example.invalid/api/v1/help/mcp"
allow = ["products"]
headers = { "X-Tools-Key" = "APP_TOOLS_KEY" }
`
	os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(manifest), 0o644)
	m, err := vessel.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_TOOLS_KEY", "secret-value")
	t.Setenv("ANTHROPIC_API_KEY", "model-key")
	ta := newApp(t, "")
	ta.login(t)
	ta.app.environ = os.Environ() // as the real app: this process's env
	cfg, err := ta.vesselConfig(dir, m, "")
	if err != nil {
		t.Fatal(err)
	}
	path := false
	for _, kv := range cfg.Env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "APP_TOOLS_KEY") || strings.EqualFold(name, "ANTHROPIC_API_KEY") {
			t.Errorf("tools' env holds %s", name)
		}
		path = path || strings.EqualFold(name, "PATH")
	}
	if !path {
		t.Errorf("tools' env lost PATH: %d entries", len(cfg.Env))
	}
}
