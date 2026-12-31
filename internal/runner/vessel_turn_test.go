package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// TestMain lets the test binary stand in for a runner's tool: it says what it got.
func TestMain(m *testing.M) {
	if os.Getenv("OAR_TEST_TOOL") == "1" {
		b, _ := io.ReadAll(os.Stdin)
		fmt.Print("tool got " + string(b))
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "live" { // a copy started by a self-restart (TestLiveRestarts)
		_ = os.WriteFile(filepath.Join(os.Args[2], "run", "restarted"), []byte(strings.Join(os.Args, " ")), 0o644)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A turn: the runner's tool runs with the call's input, the conversation is kept in its
// file (the next turn sees the first), events and the result are in the turn's folder.
func TestVesselTurn(t *testing.T) {
	dir := testVessel(t)
	folder := filepath.Join(t.TempDir(), "turn")
	exe, _ := os.Executable()
	conv := filepath.Join(t.TempDir(), "talk"+oar.Ext)
	turn := vessel.Turn{
		Prompt: "hello", Dir: dir, Conversation: conv, Env: []string{"OAR_TEST_TOOL=1"},
		Tools:  []vessel.TurnTool{{Name: "sea", Description: "the sea", Argv: []string{exe}}},
		Serial: &vessel.TurnSerial{Lock: filepath.Join(t.TempDir(), "acts.lock")},
	}
	if err := vessel.WriteTurn(folder, turn); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{calls("1", "sea", map[string]string{"island": "x"}), says("calm"), says("still calm")}}
	if code := ta.main(context.Background(), []string{"run", "--turn", folder, dir}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	r, err := vessel.ReadResult(folder)
	if err != nil || r.Final != "calm" || r.Error != "" {
		t.Fatalf("result: %+v %v", r, err)
	}
	req := ta.client.(*fakeModel).reqs
	if b, _ := json.Marshal(req[1].Messages); !strings.Contains(string(b), `tool got {\"island\":\"x\"}`) {
		t.Errorf("the tool's result: %s", b)
	}
	ev, _ := os.ReadFile(filepath.Join(folder, vessel.EventsFile))
	if !strings.Contains(string(ev), `"Tool":"sea"`) {
		t.Errorf("events: %s", ev)
	}
	// the next turn goes on in the same conversation
	turn.Prompt = "and now?"
	if err := vessel.WriteTurn(folder, turn); err != nil {
		t.Fatal(err)
	}
	if code := ta.main(context.Background(), []string{"run", "--turn", folder, dir}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	req = ta.client.(*fakeModel).reqs
	if b, _ := json.Marshal(req[len(req)-1].Messages); !strings.Contains(string(b), "hello") || !strings.Contains(string(b), "and now?") {
		t.Errorf("the second turn has not the first: %s", b)
	}
}

// A turn's CacheTTL goes into the oar's config (the client puts it on the cache points).
func TestVesselTurnCacheTTL(t *testing.T) {
	dir := testVessel(t)
	ta := newApp(t, "")
	ta.login(t)
	for _, ttl := range []string{"", "1h"} {
		cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, CacheTTL: ttl})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.CacheTTL != ttl {
			t.Errorf("CacheTTL %q, want %q", cfg.CacheTTL, ttl)
		}
	}
}

// A turn gets its vessel's [[mcp]] too (as vesselConfig): cfg.MCP is the manifest's, and the
// header env vars are gone from the env the turn's tools get (also when the turn passes one).
func TestVesselTurnMCP(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("APP_TOOLS_KEY", "x")
	ta := newApp(t, "")
	ta.login(t)
	cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Env: []string{"APP_TOOLS_KEY=x"}})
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
	path := false
	for _, kv := range cfg.Env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(name, "APP_TOOLS_KEY") {
			t.Errorf("the turn's tools' env holds %s", kv)
		}
		path = path || strings.EqualFold(name, "PATH")
	}
	if !path {
		t.Errorf("the turn's tools' env lost PATH: %d entries", len(cfg.Env))
	}
}

// The harbor's turn (an Anthropic model with a level, the Claude login, an hour's cache)
// resolves as it always has: no client of its own, no provider, the model as written, the
// oar's own auth (the login when no key is set).
func TestVesselTurnHarborModel(t *testing.T) {
	dir := testVessel(t)
	ta := newApp(t, "")
	ta.login(t)
	cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Model: "claude-opus-5-5:high", Thinking: "model", CacheTTL: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	auth, _ := oar.OwnAuth("", ta.env)
	got := fmt.Sprintf("client=%v provider=%q model=%q thinking=%q ttl=%q auth=%s same=%v", cfg.Client != nil, cfg.Provider, cfg.Model, cfg.Thinking, cfg.CacheTTL,
		oar.Which(cfg.Auth), fmt.Sprintf("%T %s", cfg.Auth, cfg.Auth.Name()) == fmt.Sprintf("%T %s", auth, auth.Name()))
	t.Log(got)
	want := fmt.Sprintf("client=false provider=\"\" model=\"claude-opus-5-5:high\" thinking=\"model\" ttl=\"1h\" auth=%s same=true", oar.Which(auth))
	if got != want {
		t.Errorf("harbor turn\n got %s\nwant %s", got, want)
	}
}

// A tool that serves an act is given only when the manifest allows the act; a tool
// without an act (the orchestrator's own) is given as it is.
// A turn's tool timing is appended to run/trace.jsonl, which the next turn does not overwrite.
func TestVesselTurnTraceLog(t *testing.T) {
	dir := testVessel(t)
	folder := filepath.Join(t.TempDir(), "turn")
	exe, _ := os.Executable()
	turn := vessel.Turn{
		Prompt: "hello", Dir: dir, Conversation: filepath.Join(t.TempDir(), "talk"+oar.Ext), Env: []string{"OAR_TEST_TOOL=1"},
		Tools:  []vessel.TurnTool{{Name: "sea", Description: "the sea", Argv: []string{exe}}},
		Serial: &vessel.TurnSerial{Lock: filepath.Join(t.TempDir(), "acts.lock")},
	}
	if err := vessel.WriteTurn(folder, turn); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	ta.client = &fakeModel{steps: []oar.Response{calls("1", "sea", map[string]string{"island": "x"}), says("calm")}}
	if code := ta.main(context.Background(), []string{"run", "--turn", folder, dir}); code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	b, _ := os.ReadFile(filepath.Join(dir, "run", "trace.jsonl"))
	var l struct{ At, Ev, Tool string }
	if err := json.Unmarshal([]byte(strings.SplitN(string(b), "\n", 2)[0]), &l); err != nil || l.Ev != "tool" || l.Tool != "sea" || l.At == "" {
		t.Errorf("trace.jsonl: %q (%v)", b, err)
	}
}

func TestVesselTurnActs(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"keeper\"\npurpose = \"keeps\"\n[allowed]\nacts = [\"spawn\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	argv := []string{"x"}
	cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Tools: []vessel.TurnTool{
		{Name: "own", Argv: argv}, {Name: "spawn", Act: "spawn", Argv: argv}, {Name: "gh", Act: "github", Argv: argv}}})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range cfg.Tools {
		names = append(names, tool.Def.Name)
	}
	if got := strings.Join(names, " "); got != "own spawn" {
		t.Errorf("tools %q, want \"own spawn\"", got)
	}
}

// A turn on an openai-compatible model brings its provider: the runner resolves it by
// protocol (its key from the environment), without settings of its own.
func TestVesselTurnProvider(t *testing.T) {
	dir := testVessel(t)
	ta := newApp(t, "")
	ta.vars["box_key"] = "k"
	cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Model: "box/qwen3:8b",
		Providers: map[string]oar.Provider{"box": {Protocol: oar.ProtocolOpenAI, URL: "http://box:11434/v1", KeyEnv: "box_key"}}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Client == nil || cfg.Provider != "box" || cfg.Model != "qwen3:8b" {
		t.Errorf("client=%v provider=%q model=%q", cfg.Client != nil, cfg.Provider, cfg.Model)
	}
	if _, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Model: "box/qwen3:8b"}); err == nil {
		t.Error("an unknown provider resolved")
	}
}

// A message that comes in the inbox reaches the running turn and is removed once taken.
func TestWatchTurnTakesTheInbox(t *testing.T) {
	folder, inbox := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(inbox, "1.md"), []byte("news: hello\n"), 0o644)
	add, done := make(chan oar.Added), make(chan struct{})
	defer close(done)
	go watchTurn(folder, inbox, add, func() {}, done)
	if a := <-add; a.ID != "1.md" || a.Text != "news: hello" {
		t.Errorf("added %+v", a)
	}
	os.WriteFile(filepath.Join(inbox, "2.md"), []byte("captain: more"), 0o644)
	if a := <-add; a.Text != "captain: more" {
		t.Errorf("added %+v", a)
	}
	if _, err := os.Stat(filepath.Join(inbox, "1.md")); err == nil {
		t.Error("a taken message stayed")
	}
}

// A message that comes while a turn runs is taken by that turn at its next step's end, a
// look that does not wait: it is offered all the time, not only now and then (20 in a row).
func TestWatchTurnOffersAllTheTime(t *testing.T) {
	defer func(p time.Duration) { turnPoll = p }(turnPoll)
	turnPoll = 20 * time.Millisecond
	for i := 0; i < 20; i++ {
		inbox := t.TempDir()
		add, done := make(chan oar.Added), make(chan struct{})
		go watchTurn("", inbox, add, func() {}, done)
		tmp := filepath.Join(inbox, "1.md.tmp") // written whole, then named, as addInbox does
		os.WriteFile(tmp, []byte("captain: mid-answer"), 0o644)
		os.Rename(tmp, filepath.Join(inbox, "1.md"))
		time.Sleep(3*turnPoll + time.Duration(i)*turnPoll/7) // the step ends somewhere later
		select {
		case a := <-add:
			if a.Text != "captain: mid-answer" {
				t.Errorf("run %d: added %+v", i, a)
			}
		default:
			t.Errorf("run %d: the turn's step end did not get the message", i)
		}
		close(done)
	}
}

// The model's words go to the voice in pieces as they come, and end whole.
func TestWordsToTheVoice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "voice.log")
	words := wordsTo(path, "v", "t1")
	read := func() (n int, all string) {
		ls, _, _ := msg.ReadVoice(path, 0)
		for _, l := range ls {
			all += l.Text
		}
		return len(ls), all
	}
	words(oar.Event{Type: oar.EventText, Text: "Hello th"})
	if n, _ := read(); n != 0 {
		t.Errorf("a half sentence was said: %d", n)
	}
	words(oar.Event{Type: oar.EventText, Text: "ere. And"})
	if _, all := read(); all != "Hello there. " {
		t.Errorf("first piece %q", all)
	}
	words(oar.Event{Type: oar.EventText, Text: " so\non"})
	words(oar.Event{Type: oar.EventMessageEnd})
	if _, all := read(); all != "Hello there. And so\non\n" {
		t.Errorf("words %q", all)
	}
}

// A message that is only "quiet" (or "·", or nothing) writes no words line, even in pieces; "quiet now" does.
func TestWordsQuietNotWritten(t *testing.T) {
	for _, c := range []struct {
		pieces []string
		want   string
	}{{[]string{"qu", "iet"}, ""}, {[]string{" · \n"}, ""}, {[]string{"\n"}, ""}, {[]string{"quiet", " now"}, "quiet now\n"}} {
		path := filepath.Join(t.TempDir(), "voice.log")
		words := wordsTo(path, "v", "t1")
		for _, p := range c.pieces {
			words(oar.Event{Type: oar.EventText, Text: p})
		}
		words(oar.Event{Type: oar.EventMessageEnd})
		ls, _, _ := msg.ReadVoice(path, 0)
		all := ""
		for _, l := range ls {
			all += l.Text
		}
		if all != c.want {
			t.Errorf("%q: voice has %q, want %q", c.pieces, all, c.want)
		}
	}
}

// A turn in a harbor's folder that brings its own typed tools (maren's harbor: say,
// recall, wake, ...) gets every tool name once, the turn's own first: the model
// refuses a tool list with a name twice.
func TestVesselTurnHarborNamesUnique(t *testing.T) {
	dir := t.TempDir()
	toml := "[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n[allowed]\nacts = [\"say\", \"answer\", \"wake\", \"chore\", \"rest\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.login(t)
	argv := []string{"x"}
	var own []vessel.TurnTool
	for _, n := range []string{"sea", "recall", "say", "answer", "wake", "chore", "rest"} {
		own = append(own, vessel.TurnTool{Name: n, Description: "maren " + n, Argv: argv})
	}
	cfg, err := ta.turnConfig(dir, vessel.Turn{Prompt: "hi", Dir: dir, Tools: own})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, tool := range cfg.Tools {
		if seen[tool.Def.Name] {
			t.Errorf("tool %q twice", tool.Def.Name)
		}
		seen[tool.Def.Name] = true
		if tool.Def.Name == "say" && tool.Def.Description != "maren say" {
			t.Errorf("say is the vessel's act, want the turn's own")
		}
	}
}

// A round has no time limit unless the caller sets one.
func TestRoundContextLimitOnlyWhenSet(t *testing.T) {
	ctx, cancel := roundContext(context.Background(), 0)
	defer cancel()
	if _, ok := ctx.Deadline(); ok {
		t.Error("a deadline without a limit")
	}
	ctx2, cancel2 := roundContext(context.Background(), time.Minute)
	defer cancel2()
	if _, ok := ctx2.Deadline(); !ok {
		t.Error("no deadline with a limit")
	}
}

// The chain check fires for the first open step that nothing holds, and not twice for the same.
func TestChainDecide(t *testing.T) {
	now := time.Now()
	mt := now.Add(-time.Hour) // score.md's mtime
	open := "# score\n- [x] S1 done #s1\n- [ ] S3 state-in-console #s3\n- [ ] S4 later #s4\n"
	line, line4 := "- [ ] S3 state-in-console #s3", "- [ ] S4 later #s4"
	near, far := []vessel.Wait{{ID: 1, Until: now.Add(10 * time.Minute)}}, []vessel.Wait{{ID: 1, Until: now.Add(5 * time.Hour)}}
	idl := "- [ ] S3 x #s3"
	for _, c := range []struct {
		name  string
		chain string
		live  []string // chain ids of the vessel's live children
		ws    []vessel.Wait
		last  chainFired
		wake  bool
		want  string
	}{
		{"open step", open, nil, nil, chainFired{}, false, line},
		{"all done", "- [x] S1 #s1\n- [x] S2 #s2\n", nil, nil, chainFired{}, false, ""},
		{"no board", "", nil, nil, chainFired{}, false, ""},
		{"line without id is an orphan", "- [ ] S2 plain\n", nil, []vessel.Wait{{ID: 1, Cmd: "x"}}, chainFired{}, false, "- [ ] S2 plain"},
		{"unrelated child running", idl + "\n", []string{"other", ""}, nil, chainFired{}, false, idl},
		{"bound child alive", idl + "\n", []string{"other", "s3"}, nil, chainFired{}, false, ""},
		{"bound child holds its step only, next fires", open, []string{"s3"}, nil, chainFired{}, false, line4},
		{"last id on the line counts", "- [ ] S3 #old x #s3\n", []string{"s3"}, nil, chainFired{}, false, ""},
		{"id inside a word is none", "- [ ] S3 a#s3\n", []string{"s3", ""}, nil, chainFired{}, false, "- [ ] S3 a#s3"},
		{"far unbound wait", idl + "\n", nil, far, chainFired{}, false, idl},
		{"near unbound wait holds nothing", idl + "\n", nil, near, chainFired{}, false, idl},
		{"unbound wait for a deckhand holds nothing", idl + "\n", nil, []vessel.Wait{{ID: 1, Child: "d1"}}, chainFired{}, false, idl},
		{"unbound when_cmd wait holds nothing", idl + "\n", nil, []vessel.Wait{{ID: 1, Cmd: "gh pr view 3"}}, chainFired{}, false, idl},
		{"bound wait holds", idl + "\n", nil, []vessel.Wait{{ID: 1, Until: now.Add(5 * time.Hour), Line: "s3"}}, chainFired{}, false, ""},
		{"bound when_cmd wait holds", idl + "\n", nil, []vessel.Wait{{ID: 1, Cmd: "x", Line: "s3"}}, chainFired{}, false, ""},
		{"wait bound elsewhere holds nothing", idl + "\n", nil, []vessel.Wait{{ID: 1, Cmd: "x", Line: "s9"}}, chainFired{}, false, idl},
		{"same line already fired", open, nil, nil, chainFired{Line: line, MTime: mt, At: now.Add(-time.Minute)}, true, ""},
		{"file changed after a plain turn", open, nil, nil, chainFired{Line: line, MTime: mt.Add(-time.Hour), At: now.Add(-time.Minute)}, false, line},
		{"file changed after a chain wake", open, nil, nil, chainFired{Line: line, MTime: mt.Add(-time.Hour), At: now.Add(-time.Minute)}, true, ""},
		{"same line after 30 min", open, nil, nil, chainFired{Line: line, MTime: mt, At: now.Add(-31 * time.Minute)}, true, line},
		{"another line", open, nil, nil, chainFired{Line: "- [ ] S2 x #s2", MTime: mt, At: now}, true, line},
		{"own tag fires", "- [ ] A @harbor-vant #a\n- [ ] B #b\n", nil, nil, chainFired{}, false, "- [ ] A @harbor-vant #a"},
		{"other tag skipped, next untagged fires", "- [ ] A @harbor #a\n- [ ] B plain #b\n", nil, nil, chainFired{}, false, "- [ ] B plain #b"},
		{"other tag only", "- [ ] A @harbor #a\n", nil, nil, chainFired{}, false, ""},
		{"untagged fires", "- [ ] B plain #b\n", nil, nil, chainFired{}, false, "- [ ] B plain #b"},
		{"waits on the captain skipped, next fires", "- [ ] A ⌛ captain #a\n- [ ] B plain #b\n", nil, nil, chainFired{}, false, "- [ ] B plain #b"},
		{"waits on the captain only", "- [ ] A ⌛ captain #a\n", nil, nil, chainFired{}, false, ""},
	} {
		if got := chainDecide(c.chain, "harbor-vant", mt, c.live, c.ws, c.last, c.wake, now); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// The chain wake reaches the harbor as the vessel's own wake (plain text, like "[wake N] ..."),
// never as the captain's ask: no "captain:" label, no id, and no line of the captain's in its voice.
func TestChainWakeNotAsPerson(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"the captain's companion\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [x] S1 #s1\n- [ ] S2 next #s2\n"), 0o644)
	newApp(t, "").chainCheck(dir, false)
	got := takeInbox(filepath.Join(dir, "run", "inbox"))
	if got != chainWake+"- [ ] S2 next #s2" {
		t.Errorf("inbox: %q, want the plain chain wake, not the captain's words", got)
	}
	m, _ := vessel.Read(dir)
	if b, _ := os.ReadFile(m.VoiceFile(dir)); strings.Contains(string(b), "from captain") {
		t.Errorf("voice has a line from captain: %q", b)
	}
}

// chainCheck: a live child whose run/chainline is the step's id holds the wake back; another child's does not.
func TestChainCheckBoundChild(t *testing.T) {
	root := t.TempDir()
	dir, kid := filepath.Join(root, "harbor"), filepath.Join(root, "vessels", "d1", "run")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.MkdirAll(kid, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] S2 next #s2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(kid, "parent"), []byte("harbor\n"), 0o644)
	_ = os.WriteFile(filepath.Join(kid, LiveLock), []byte(strconv.Itoa(os.Getpid())), 0o644) // alive: this test
	for id, want := range map[string]string{"s2": "", "s9": chainWake + "- [ ] S2 next #s2"} {
		_ = os.WriteFile(filepath.Join(kid, "chainline"), []byte(id+"\n"), 0o644)
		_ = os.Remove(filepath.Join(dir, "run", "chain.fired"))
		newApp(t, "").chainCheck(dir, false)
		if got := takeInbox(filepath.Join(dir, "run", "inbox")); got != want {
			t.Errorf("child on %s: inbox %q, want %q", id, got, want)
		}
	}
}

// The board shows each open step of this place with its holder: a bound kid, a bound wait (its day when not
// today), ⌛, or ORPHAN; done steps and another place's are left out; at most 15 lines, the first 90 runes each.
func TestScoreBoard(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	board := "# score\n- [ ] A kid's #a\n- [ ] B waits #b\n- [ ] C on the captain ⌛ #c\n- [ ] D nobody #d\n- [ ] E today #e\n- [x] F done #f\n- [ ] G other place @harbor #g\n"
	ws := []vessel.Wait{{ID: 3, Until: time.Date(2026, 12, 14, 8, 37, 0, 0, time.Local), Line: "b"}, {ID: 4, Until: time.Date(2026, 12, 13, 8, 37, 0, 0, time.Local), Line: "#e"},
		{ID: 5, Cmd: "gh pr view 3"}} // unbound: holds nothing
	want := "Score (5 open):\n" +
		"- [ ] A kid's #a — ⚓d1\n" +
		"- [ ] B waits #b — #3 Mon 08:37\n" +
		"- [ ] C on the captain ⌛ #c — ⌛\n" +
		"- [ ] D nobody #d — ORPHAN\n" +
		"- [ ] E today #e — #4 08:37"
	if got := scoreBoard(scoreSteps(board, "harbor-vant", []kid{{"d1", "a"}, {"d2", ""}}, ws, now)); got != want {
		t.Errorf("board:\n%s\nwant:\n%s", got, want)
	}
	if got, want := scoreBoard(scoreSteps("- [x] done #a\n- [ ] no id\n", "harbor", []kid{{"d1", ""}}, []vessel.Wait{{ID: 1, Cmd: "x"}}, now)), "Score (1 open):\n- [ ] no id — ORPHAN (no id)"; got != want {
		t.Errorf("a line without id: %q, want %q", got, want)
	}
	var long strings.Builder
	for i := range 17 {
		fmt.Fprintf(&long, "- [ ] %s #s%d\n", strings.Repeat("x", 100), i)
	}
	lines := strings.Split(scoreBoard(scoreSteps(long.String(), "harbor", nil, nil, now)), "\n")
	if len(lines) != 17 || lines[0] != "Score (17 open):" || lines[16] != "… 2 more" || lines[1] != "- [ ] "+strings.Repeat("x", 84)+" — ORPHAN" {
		t.Errorf("capped board: %d lines %q", len(lines), lines)
	}
}

// A step only ⌛ holds for more than 48 h reads STALE with its whole days (run/score-since keeps since when); a fresh
// ⌛ is not, nor a ⌛ line a wait now holds (it drops out of the file); a new ⌛ step starts now.
func TestScoreStale(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] A fresh ⌛ #a\n- [ ] B old ⌛ #b\n- [ ] C waited ⌛ #c\n- [ ] D new ⌛ #d\n"), 0o644)
	now := time.Now()
	since := map[string]time.Time{"a": now.Add(-time.Hour), "b": now.Add(-73 * time.Hour), "c": now.Add(-100 * time.Hour)}
	var f strings.Builder
	for _, id := range []string{"a", "b", "c"} {
		fmt.Fprintf(&f, "%s %s\n", id, since[id].Format(time.RFC3339))
	}
	_ = os.WriteFile(filepath.Join(dir, "run", "score-since"), []byte(f.String()), 0o644)
	if _, err := vessel.AddWait(dir, vessel.Wait{Cmd: "x", Line: "c"}); err != nil {
		t.Fatal(err)
	}
	board := scoreBoard(newApp(t, "").score(dir))
	t.Logf("board:\n%s", board)
	lines := strings.Split(board, "\n")
	if len(lines) != 5 || lines[1] != "- [ ] A fresh ⌛ #a — ⌛" || lines[2] != "- [ ] B old ⌛ #b — ⌛ STALE 3d: move or drop" ||
		strings.Contains(lines[3], "STALE") || !strings.Contains(lines[3], "— #") || lines[4] != "- [ ] D new ⌛ #d — ⌛" {
		t.Errorf("board:\n%s", board)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "run", "score-since"))
	if got := string(b); !strings.Contains(got, "b "+since["b"].Format(time.RFC3339)) || strings.Contains(got, "c ") || !strings.Contains(got, "d ") {
		t.Errorf("run/score-since: %q", got)
	}
}

// Rest is refused once in a turn while an ORPHAN step is open; the second call passes.
func TestRestRefusedOnce(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n[allowed]\nacts = [\"rest\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] A on the captain ⌛ #a\n- [ ] B nobody #b7\n"), 0o644)
	m, _ := vessel.Read(dir)
	ta := newApp(t, "")
	rest := func(tools []oar.Tool) (string, error) {
		for _, tl := range tools {
			if tl.Def.Name == "rest" {
				return tl.Run(context.Background(), json.RawMessage(`{}`))
			}
		}
		t.Fatal("no rest tool")
		return "", nil
	}
	tools := ta.harborActs(dir, m)
	_, err := rest(tools)
	if want := "rest refused: ORPHAN #b7: bind a wake or chore (line), mark it ⌛, or delete the line"; err == nil || err.Error() != want {
		t.Fatalf("first rest: %v, want %q", err, want)
	}
	if exists(filepath.Join(dir, "run", "rest")) {
		t.Error("a refused rest left run/rest")
	}
	if out, err := rest(tools); err != nil || !exists(filepath.Join(dir, "run", "rest")) {
		t.Errorf("second rest in the turn: %q %v", out, err)
	}
	_ = os.Remove(filepath.Join(dir, "run", "rest"))
	if _, err := vessel.AddWait(dir, vessel.Wait{Cmd: "x", Line: "b7"}); err != nil {
		t.Fatal(err)
	}
	if out, err := rest(ta.harborActs(dir, m)); err != nil { // bound now: no orphan
		t.Errorf("rest with every step held: %q %v", out, err)
	}
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] B nobody #b7\n- [ ] C no id\n"), 0o644)
	_, err = rest(ta.harborActs(dir, m))
	if want := "rest refused: ORPHAN (no id) - [ ] C no id: give it a #id and bind a wake or chore (line), mark it ⌛, or delete the line"; err == nil || err.Error() != want {
		t.Errorf("a line without id: %v, want %q", err, want)
	}
}

// The wake tool binds its wait to a score step (line "#s3" or "s3"); a bad id is refused.
func TestWakeLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n[allowed]\nacts = [\"wake\"]\n"), 0o644)
	m, _ := vessel.Read(dir)
	wake := newApp(t, "").harborActs(dir, m)[1]
	if wake.Def.Name != "wake" {
		t.Fatalf("tool %s", wake.Def.Name)
	}
	if out, err := wake.Run(context.Background(), json.RawMessage(`{"in":"2h","line":"#s3"}`)); err != nil {
		t.Fatalf("wake: %q %v", out, err)
	}
	if _, err := wake.Run(context.Background(), json.RawMessage(`{"in":"2h","line":"S 3"}`)); err == nil {
		t.Error("a bad step id passed")
	}
	if ws := vessel.Waits(dir); len(ws) != 1 || ws[0].Line != "s3" {
		t.Errorf("waits: %+v", ws)
	}
}

// Any vessel with notes/score.md gets the orphan wake, a harbor or not; one without it gets nothing.
func TestChainCheckAnyVessel(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keeper")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"keeper\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "chain.md"), []byte("- [ ] old log step #o1\n"), 0o644) // no fallback
	newApp(t, "").chainCheck(dir, false)
	if got := takeInbox(filepath.Join(dir, "run", "inbox")); got != "" || exists(filepath.Join(dir, "run", "chain.fired")) {
		t.Errorf("no score.md, but inbox %q", got)
	}
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] K1 measure #k1\n"), 0o644)
	if _, err := vessel.AddWait(dir, vessel.Wait{Cmd: "x"}); err != nil { // unbound: holds nothing
		t.Fatal(err)
	}
	newApp(t, "").chainCheck(dir, false)
	if got := takeInbox(filepath.Join(dir, "run", "inbox")); got != chainWake+"- [ ] K1 measure #k1" {
		t.Errorf("orphan wake of a keeper: %q", got)
	}
}

// chainCheck: an unbound when_cmd wait holds no step: the orphan still wakes the harbor.
func TestChainCheckUnboundWait(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] S2 next #s2\n"), 0o644)
	if _, err := vessel.AddWait(dir, vessel.Wait{Cmd: "gh pr view 3"}); err != nil {
		t.Fatal(err)
	}
	newApp(t, "").chainCheck(dir, false)
	if got := takeInbox(filepath.Join(dir, "run", "inbox")); got != chainWake+"- [ ] S2 next #s2" {
		t.Errorf("an unbound wait held the step: inbox %q", got)
	}
}

// A turn's message starts with the board when this place has open steps; a vessel without score.md gets none.
func TestScoreInTurnMessage(t *testing.T) {
	for _, board := range []bool{true, false} {
		dir := filepath.Join(t.TempDir(), "harbor")
		_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
		_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
		if board {
			_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("# score\n- [ ] D nobody #d\n- [ ] C on the captain ⌛ #c\n"), 0o644)
		}
		ta := newApp(t, "")
		ta.login(t)
		ta.vars[SeaEnv] = t.TempDir()
		ta.client = &fakeModel{steps: []oar.Response{says("ok")}}
		_ = addInbox(filepath.Join(dir, "run", "inbox"), "news: a deckhand is back")
		ta.ownTurn(context.Background(), dir)
		req := ta.client.(*fakeModel).reqs
		if len(req) == 0 {
			t.Fatal("no request")
		}
		b, _ := json.Marshal(req[0].Messages)
		want, _ := json.Marshal("Score (2 open):\n- [ ] D nobody #d — ORPHAN\n- [ ] C on the captain ⌛ #c — ⌛\n\nnews: a deckhand is back")
		if got := strings.Contains(string(b), strings.Trim(string(want), `"`)); got != board {
			t.Errorf("board %v: message %s", board, b)
		}
		if !board && strings.Contains(string(b), "Score (") {
			t.Errorf("no score.md, but a board: %s", b)
		}
	}
}

// A tidewater link starts with the first STALE step to move or drop, after the board.
func TestStaleFirstInTide(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.MkdirAll(filepath.Join(dir, "notes"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "notes", "score.md"), []byte("- [ ] C on the captain ⌛ #c\n- [ ] E on the captain ⌛ #e\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "run", "score-since"), []byte("c "+time.Now().Add(-50*time.Hour).Format(time.RFC3339)+"\ne "+time.Now().Add(-80*time.Hour).Format(time.RFC3339)+"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("ok")}}
	_ = addInbox(filepath.Join(dir, "run", "inbox"), tidewaterText)
	ta.ownTurn(context.Background(), dir)
	req := ta.client.(*fakeModel).reqs
	if len(req) == 0 {
		t.Fatal("no request")
	}
	b, _ := json.Marshal(req[0].Messages)
	want, _ := json.Marshal("— ⌛ STALE 3d: move or drop\n\nFirst: STALE #c (⌛ 2d): move it (bind a wake or chore, or a next step) or drop the line.\n" + tidewaterText)
	if !strings.Contains(string(b), strings.Trim(string(want), `"`)) {
		t.Errorf("tidewater message: %s", b)
	}
}

// A turn commit ships the board between places: notes/score.md is shared memory (not all of notes/).
func TestSharedMemoryScore(t *testing.T) {
	if !slices.Contains(sharedMemory, "notes/score.md") || slices.Contains(sharedMemory, "notes") {
		t.Errorf("sharedMemory: %q", sharedMemory)
	}
}
