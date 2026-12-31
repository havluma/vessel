package vessel

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
)

const harborLike = `# the harbor
[vessel]
name    = "harbor"
kind    = "harbor"
born    = 2026-10-29
purpose = "Ada's steady companion"  # not "this"
person  = "Ada"

[needs]
runner = "oar"
model  = "default"
tools  = { git = "*", gh = "*" }

[content]
memory = "memory.md"
voice  = "voice.log"
skills = ["../repos/_all/skills/"]

[allowed]
files    = { read = ["<home>/**"], write = ["./**"] }
commands = ["maren *", "gh *", "git *"]

[outside]
conversation = { where = "<home>/sessions/harbor/", travels = "friends" }
`

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "vessel.toml", harborLike)
	m, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "harbor" || m.Kind != "harbor" || m.Purpose != "Ada's steady companion" || m.PersonName() != "Ada" || m.Runner != "oar" || m.Model != "default" ||
		m.Memory != "memory.md" || m.Voice != "voice.log" || strings.Join(m.Commands, "|") != "maren *|gh *|git *" {
		t.Fatalf("read %+v", m)
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"bare\"\n")
	if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "has no purpose") || !strings.Contains(err.Error(), "vessel.toml") {
		t.Fatalf("a missing purpose: %v", err)
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"utter\"\npurpose = \"a companion\"\n[needs]\nmodel = \"vant/lfm3:latest\"\nurl = \"http://vant:11434/v1\"  # Ollama\n")
	if m, err := Read(dir); err != nil || m.Model != "vant/lfm3:latest" || m.URL != "http://vant:11434/v1" || m.Commands != nil || m.MaxSteps() != DefaultSteps || m.PersonName() != "captain" {
		t.Fatalf("read %+v %v", m, err)
	} else if p := m.Providers()["vant"]; p.URL != "http://vant:11434/v1" || p.Protocol != "" {
		t.Fatalf("providers %+v", m.Providers())
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"az\"\npurpose = \"p\"\n[needs]\nmodel = \"az/gpt-5\"\n[provider]\nurl = \"https://r.example/v1\"\nkey_env = \"AZ\"\n[provider.header]\napi-key = \"$AZ\"\n")
	if m, err := Read(dir); err != nil || m.Providers()["az"].KeyEnv != "AZ" || m.Providers()["az"].Header["api-key"] != "$AZ" || m.Providers()["az"].URL != "https://r.example/v1" {
		t.Fatalf("read %+v %v", m, err)
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"x\"\npurpose = \"p\"\n[needs]\nsteps = 12 # a short turn\n[content]\nself = \"SELF.md\"\n")
	if m, err := Read(dir); err != nil || m.MaxSteps() != 12 || m.Self != "SELF.md" {
		t.Fatalf("read %+v %v", m, err)
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"wick\"\npurpose = \"p\"\n[needs]\nrepos = [\"havluma/vessel\"]\n[allowed]\nacts = [\n  \"spawn\",  # a child\n  \"github\",\n]\n")
	if m, err := Read(dir); err != nil || strings.Join(m.Repos, "|") != "havluma/vessel" || strings.Join(m.Acts, "|") != "spawn|github" {
		t.Fatalf("read %+v %v", m, err)
	}
	if _, err := Read(t.TempDir()); err == nil {
		t.Fatal("a folder without vessel.toml is not a vessel")
	}
	write(t, dir, "vessel.toml", "[vessel]\nname = \"x\"\n")
	if _, err := Read(dir); err == nil {
		t.Fatal("a vessel needs a purpose")
	}
}

// A waits file an older writer left holds the person's words' id under the legacy key; it still
// reads into Person, and a new write keeps it under "person".
func TestWaitLegacyPersonKey(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	old := `[{"id":1,"until":"2026-12-31T10:05:00Z","then":"t","by":"captain","erik":"3193403","sib":"harbor·laptop","added":"2026-12-31T10:00:00Z"}]`
	_ = os.WriteFile(filepath.Join(dir, "run", "waits.json"), []byte(old), 0o644)
	ws := Waits(dir)
	if len(ws) != 1 || ws[0].Person != "3193403" || ws[0].Sib != "harbor·laptop" || ws[0].ID != 1 || ws[0].Until.IsZero() {
		t.Fatalf("old form read: %+v", ws)
	}
	if err := ChangeWaits(dir, func(ws []Wait) []Wait { return ws }); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "run", "waits.json"))
	if !strings.Contains(string(b), `"person": "3193403"`) || strings.Contains(string(b), `"erik"`) {
		t.Fatalf("rewritten: %s", b)
	}
	if ws := Waits(dir); len(ws) != 1 || ws[0].Person != "3193403" {
		t.Fatalf("new form read: %+v", ws)
	}
}

func TestSay(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{Name: "harbor"}
	at := time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC)
	if err := SayAt(dir, m, at, msg.Learned, "turn", "one thing"); err != nil {
		t.Fatal(err)
	}
	if err := SayAt(dir, m, at, msg.Made, "", strings.Repeat("é", VoiceMax)); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "voice.log"))
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || lines[0] != "2026-11-19T08:00:00Z [learned from harbor · turn] one thing" {
		t.Fatalf("voice.log: %q", b)
	}
	vs, _, err := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0)
	if err != nil || len(vs) != 2 || vs[1].From != "harbor" || !strings.HasSuffix(vs[1].Text, "…") || len(vs[1].Text) > VoiceMax+4 {
		t.Fatalf("read back: %v %+v", err, vs)
	}
	m.Voice = "said/harbor.log"
	if got := m.VoiceFile(dir); got != filepath.Join(dir, "said", "harbor.log") {
		t.Fatalf("voice file %s", got)
	}
}

func TestWorkAndWrite(t *testing.T) {
	dir, work := t.TempDir(), t.TempDir()
	write(t, dir, "vessel.toml", "[vessel]\nname = \"bo.readme\"\npurpose = \"p\"\nwork = "+strconv.Quote(work)+"\n[allowed]\nfiles = { read = [\"**\"], write = [\"README.md\", \"src/**\"] }\nacts = [\"say\"]\n")
	m, err := Read(dir)
	if err != nil || m.Work != work || strings.Join(m.Write, "|") != "README.md|src/**" || m.WorkDir(dir) != work {
		t.Fatalf("read %+v %v", m, err)
	}
	for p, want := range map[string]bool{"README.md": true, "src/a/b.go": true, "src/x": true, "other.md": false, "../README.md": false, filepath.Join(work, "README.md"): true, filepath.Join(dir, "README.md"): false} {
		if Writable(work, m.Write, p) != want {
			t.Errorf("Writable(%s) != %v", p, want)
		}
	}
	base := oar.Tools(oar.Guard{Root: work}, nil, nil)
	var sent string
	tools := SayTo(Tools(dir, m, base, nil), func(_ context.Context, to, _, text string) (string, error) { sent = to + ":" + text; return "ok", nil })
	byName := map[string]oar.Tool{}
	for _, tl := range tools {
		byName[tl.Def.Name] = tl
	}
	if _, err := byName["write"].Run(context.Background(), []byte(`{"path":"README.md","content":"hi"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := byName["write"].Run(context.Background(), []byte(`{"path":"x.md","content":"hi"}`)); err == nil {
		t.Fatal("x.md written")
	}
	if _, err := byName["say"].Run(context.Background(), []byte(`{"to":"bo","text":"a $b; c"}`)); err != nil || sent != "bo:a $b; c" {
		t.Fatalf("say to: %q %v", sent, err)
	}
	if _, ok := byName["bash"]; ok {
		t.Fatal("bash offered")
	}
	if !strings.Contains(Intro(dir, m), "only these in "+work) {
		t.Fatal("intro does not give the hands")
	}
}

func TestIntroNoTmp(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{Name: "x", Purpose: "p", Write: []string{"a.md"}}
	if !strings.Contains(Intro(dir, m), "never /tmp") {
		t.Fatal("intro does not forbid /tmp")
	}
}

func TestSayState(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{Name: "x", Purpose: "p"}
	for _, tl := range Tools(dir, m, nil, nil) {
		if tl.Def.Name == "say" {
			if _, err := tl.Run(context.Background(), []byte(`{"kind":"state","text":"PR green"}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	v, _, err := msg.ReadVoice(m.VoiceFile(dir), 0)
	if err != nil || len(v) != 1 || v[0].About != StateAbout || v[0].Kind != msg.Made || v[0].Text != "PR green" {
		t.Fatalf("voice %+v %v", v, err)
	}
}

func TestPokeSkipsDeckhand(t *testing.T) {
	sea := t.TempDir()
	mk := func(name, extra string) string {
		d := filepath.Join(sea, name)
		os.MkdirAll(filepath.Join(d, "run"), 0o755)
		write(t, d, "vessel.toml", "[vessel]\nname = \""+name+"\"\npurpose = \"a test\"\n"+extra)
		return d
	}
	ear := mk("keeper-ear", "[listen]\nmodel = \"m\"\n")
	deck := mk("slice-x", "")
	write(t, deck, "vessel.toml", "[vessel]\nname = \"slice-x\"\nkind = \"deckhand\"\npurpose = \"a test\"\n")
	keep := mk("keeper-y", "")
	poked := func() bool { _, err := os.Stat(filepath.Join(ear, "run", HearPoke)); return err == nil }
	Poke(deck)
	if poked() {
		t.Fatal("a deckhand poked a keeper")
	}
	Poke(keep)
	if !poked() {
		t.Fatal("a keeper did not poke a hearing sibling")
	}
	m, _ := Read(ear)
	if v := Voices(ear, m); v["slice-x"] != "" || v["keeper-y"] == "" {
		t.Fatalf("voices: %v", v)
	}
}

// Read-only verbs pass for every vessel, whatever its [allowed] commands; writes stay refused.
func TestReadOnlyCommands(t *testing.T) {
	harbor := []string{"maren *", "gh *", "git *", "curl *"}
	for _, c := range []struct {
		cmd string
		ok  bool
	}{
		{"ls x", true}, {"grep -n a f | head", true}, {"sed -n 1,5p f", true}, {"cat f | wc -l", true},
		{"git log --oneline | head -3", true}, {"grep -in a f", true}, {"date", true}, {"pwd", true},
		{"ls > f", false}, {"sed -i s/a/b/ f", false}, {"cat f | tee g", false}, {"rm f", false},
		{"grep a f | sh", false}, {"sed s/a/b/ f", false}, {"sed -n -i 1p f", false}, {"sed -n w/x f", false},
		{"awk 'BEGIN{system(\"rm f\")}'", false}, {"ls -delete", false}, {"date -s 1", false},
	} {
		if why := CommandAllowed(harbor, c.cmd); (why == "") != c.ok {
			t.Errorf("%q: ok %v, got %q", c.cmd, c.ok, why)
		}
	}
}

// The voice kind words are aliases of the say kinds; any other word is refused.
func TestKindOfAliases(t *testing.T) {
	for _, c := range []struct {
		in   string
		want msg.Kind
		ok   bool
	}{
		{"made", msg.Done, true}, {" State ", msg.Tell, true}, {"need", msg.Ask, true},
		{"", msg.Tell, true}, {"tell", msg.Tell, true}, {"bogus", "", false},
	} {
		if got, ok := KindOf(c.in); got != c.want || ok != c.ok {
			t.Errorf("KindOf(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
