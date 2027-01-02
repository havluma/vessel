package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// A live vessel runs its turn command for a message in its inbox, holds its lock while it
// lives, and ends on live.stop with the lock gone.
func TestLive(t *testing.T) {
	dir := t.TempDir()
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(run, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	_ = os.WriteFile(filepath.Join(run, "ended"), nil, 0o644) // an end of an earlier life: a new life can end again
	ta.app.environ = append(ta.app.environ, "VESSEL_LIVE_HELPER="+run, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir, os.Args[0], "-test.run=TestLiveHelper"}) }()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(filepath.Join(run, LiveLock)); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no live.lock")
		}
	}
	if err := os.WriteFile(filepath.Join(run, "inbox", "1.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if _, err := os.Stat(filepath.Join(run, LiveLock)); err == nil {
		t.Error("live.lock is left")
	}
	if exists(filepath.Join(run, "ended")) {
		t.Error("run/ended of an earlier life is left")
	}
	if b, _ := os.ReadFile(filepath.Join(run, "heard")); string(b) != "hello" || !strings.Contains(ta.out.String(), "stopped") {
		t.Errorf("heard %q, out %q", b, ta.out.String())
	}
	if s := vessel.State(dir); !strings.HasSuffix(s, " waits") {
		t.Errorf("state after its turn: %q", s)
	}
}

// TestLiveHelper is the turn command of TestLive: it takes the message and asks to stop.
func TestLiveHelper(t *testing.T) {
	run := os.Getenv("VESSEL_LIVE_HELPER")
	if run == "" {
		t.Skip("the turn command of TestLive")
	}
	f := filepath.Join(run, "inbox", "1.md")
	b, _ := os.ReadFile(f)
	_ = os.Remove(f)
	_ = os.WriteFile(filepath.Join(run, "heard"), b, 0o644)
	if os.Getenv("VESSEL_LIVE_MOVE") != "" { // it ends: its folder is archived
		if err := os.Rename(filepath.Dir(run), filepath.Dir(run)+"-gone"); err != nil {
			t.Fatal(err)
		}
		return
	}
	if exe := os.Getenv("VESSEL_LIVE_SWAP"); exe != "" { // a tide puts a new binary in place during the turn
		later := time.Now().Add(time.Hour)
		_ = os.Chtimes(exe, later, later)
		time.Sleep(3 * liveTickTest)
		_ = os.WriteFile(filepath.Join(run, "heard"), []byte(fmt.Sprint("restarted in the turn: ", exists(filepath.Join(run, "restarted")))), 0o644)
		return
	}
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
}

const liveTickTest = 100 * time.Millisecond

// The tidewater text tells the link to reflect on one item, and to answer only · when nothing is open.
func TestTidewaterReflects(t *testing.T) {
	if !strings.Contains(tidewaterText, "notes/reflect.md") || !strings.HasSuffix(tidewaterText, "answer only ·") {
		t.Errorf("tidewaterText lacks the reflect rule: %q", tidewaterText)
	}
}

// The tidewater message names the threads a wake already holds; with no open wait, it is the plain text.
func TestTideMessage(t *testing.T) {
	dir := t.TempDir()
	if got := tideMessage(dir); strings.Contains(got, "Parked") {
		t.Errorf("no wait, but %q", got)
	}
	at := time.Date(2026, 11, 27, 15, 4, 0, 0, time.Local)
	if _, err := vessel.AddWait(dir, vessel.Wait{Until: at, Then: "look at the PR"}); err != nil {
		t.Fatal(err)
	}
	got := tideMessage(dir)
	if !strings.HasPrefix(got, tidewaterText) || !strings.Contains(got, "Parked") || !strings.Contains(got, "#1 Fri 15:04 — look at the PR") { // not today: its day
		t.Errorf("one wait: %q", got)
	}
	today := time.Now().Add(time.Minute)
	if _, err := vessel.AddWait(dir, vessel.Wait{Until: today, Then: "soon"}); err != nil {
		t.Fatal(err)
	}
	if got := tideMessage(dir); !strings.Contains(got, "#2 "+today.Format("15:04")+" — soon") {
		t.Errorf("a wait today: %q", got)
	}
}

// An idle live vessel with tidewater = true gives itself one message (and a line in
// run/tidewater.log); with tidewater off, it stays quiet.
func TestLiveTidewater(t *testing.T) {
	for _, on := range []bool{true, false} {
		dir, _ := selfUp(t)
		run := filepath.Join(dir, "run")
		toml := "[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = " + fmt.Sprint(on) + "\n"
		_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(toml), 0o644)
		ta := newApp(t, "")
		ta.app.environ = append(ta.app.environ, "VESSEL_LIVE_HELPER="+run, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		ended := make(chan int)
		go func() { ended <- ta.main(ctx, []string{"live", dir, os.Args[0], "-test.run=TestTidewaterHelper"}) }()
		if !on { // with tidewater the first link comes at once and the helper stops live: the lock may be gone before a poll sees it
			waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
			time.Sleep(5 * liveTickTest)
			_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
		}
		if code := <-ended; code != 0 {
			t.Fatalf("live ended with %d: %s", code, ta.err.String())
		}
		cancel()
		heard, _ := os.ReadFile(filepath.Join(run, "heard"))
		log, _ := os.ReadFile(filepath.Join(run, "tidewater.log"))
		if on != strings.HasPrefix(string(heard), "No one asks right now.") || on != (strings.Count(string(log), "\n") == 1) || oldest(filepath.Join(run, "inbox")) != "" {
			t.Errorf("tidewater %v: heard %q, log %q", on, heard, log)
		}
	}
}

// A tidewater answer of "·" and then more lines ("·\n\ntalk") is an empty link, as a bare "·" is (it looped ~7 s apart).
// So is one that ends in a "·" line, unless its turn called a tool: what it did must stay in the history.
func TestOwnTurnDotThenTalkIsEmpty(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	ta.client = &fakeModel{steps: []oar.Response{says("·\n\ntalk"), says("a thought\n·"), calls("1", "read", map[string]string{"path": "vessel.toml"}), says("a thought\n·")}}
	for i, want := range []bool{true, true, false} {
		_ = addInbox(filepath.Join(dir, "run", "inbox"), tidewaterText)
		ta.ownTurn(context.Background(), dir)
		if ta.app.empty != want {
			t.Errorf("link %d: empty %v, want %v", i+1, ta.app.empty, want)
		}
	}
}

// A tidewater link whose answer ends in a "·" line is empty; a real message's answer that ends so is not.
func TestOwnTurnLastLineDotIsEmptyOnlyOnALink(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "harbor")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"harbor\"\nkind = \"harbor\"\npurpose = \"p\"\n"), 0o644)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	answer := "Quiet at 10:05, nothing new.\n\n·"
	ta.client = &fakeModel{steps: []oar.Response{says(answer), says(answer)}}
	for _, c := range []struct {
		text string
		want bool
	}{{tidewaterText, true}, {"hello", false}} {
		_ = addInbox(filepath.Join(dir, "run", "inbox"), c.text)
		ta.ownTurn(context.Background(), dir)
		if ta.app.empty != c.want {
			t.Errorf("%.20q: empty %v, want %v", c.text, ta.app.empty, c.want)
		}
	}
}

// A tidewater link with words keeps a nap of at least one tick before the next link: tide links never
// come back to back.
func TestLiveTidewaterWordsKeepNap(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n"), 0o644)
	liveTick = time.Second // watching sleeps a second at a time
	ta := newApp(t, "")
	ta.login(t)
	ta.vars[SeaEnv] = t.TempDir()
	sm := &stampModel{fakeModel: fakeModel{steps: []oar.Response{says("words"), says("more words"), says("words again")}}}
	ta.client = sm
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		sm.smu.Lock()
		n := len(sm.at)
		sm.smu.Unlock()
		if n >= 3 {
			break
		}
	}
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if len(sm.at) < 3 {
		t.Fatalf("%d links: %s", len(sm.at), ta.err.String())
	}
	for i := 1; i < 3; i++ {
		if gap := sm.at[i].Sub(sm.at[i-1]); gap < liveTick {
			t.Errorf("link %d came %v after a link with words, want at least %v", i+1, gap, liveTick)
		}
	}
}

// A tidewater link whose turn failed (vant, 27 Nov: a refusal, ~50 links in 3 min) fires the next
// link one minute look later (not at once, not never), on the full model (run/tidewater.full).
func TestLiveTidewaterFailedLink(t *testing.T) {
	dir, _ := selfUp(t)
	run := filepath.Join(dir, "run")
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"t\"\npurpose = \"p\"\ntidewater = true\n"), 0o644)
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "VESSEL_LIVE_HELPER="+run, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir, os.Args[0], "-test.run=TestTidewaterFailHelper"}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	time.Sleep(30 * liveTickTest)
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	heard, _ := os.ReadFile(filepath.Join(run, "heard"))
	links := strings.Fields(string(heard)) // start,end,model per link
	if len(links) < 2 {
		t.Fatalf("no link after a failed one: %q", heard)
	}
	for i := 1; i < len(links); i++ {
		var s, e, ps, pe int64
		var model, pmodel string
		_, _ = fmt.Sscanf(strings.ReplaceAll(links[i], ",", " "), "%d %d %s", &s, &e, &model)
		_, _ = fmt.Sscanf(strings.ReplaceAll(links[i-1], ",", " "), "%d %d %s", &ps, &pe, &pmodel)
		if gap := time.Duration(s - pe); gap < liveTickTest*9/10 || model != "full" {
			t.Errorf("link %d came %v after a failed one, on %s", i, gap, model)
		}
	}
}

// TestTidewaterFailHelper is the turn command of TestLiveTidewaterFailedLink: it takes the message and fails.
func TestTidewaterFailHelper(t *testing.T) {
	run := os.Getenv("VESSEL_LIVE_HELPER")
	if run == "" {
		t.Skip("the turn command of TestLiveTidewaterFailedLink")
	}
	start, model := time.Now().UnixNano(), "light"
	if os.Remove(filepath.Join(run, "tidewater.full")) == nil {
		model = "full"
	}
	_ = takeInbox(filepath.Join(run, "inbox"))
	f, _ := os.OpenFile(filepath.Join(run, "heard"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	fmt.Fprintf(f, "%d,%d,%s\n", start, time.Now().UnixNano(), model)
	f.Close()
	t.Fatal("refused")
}

// TestTidewaterHelper is the turn command of TestLiveTidewater: it takes the message and asks to stop.
func TestTidewaterHelper(t *testing.T) {
	run := os.Getenv("VESSEL_LIVE_HELPER")
	if run == "" {
		t.Skip("the turn command of TestLiveTidewater")
	}
	b := takeInbox(filepath.Join(run, "inbox"))
	_ = os.WriteFile(filepath.Join(run, "heard"), []byte(b), 0o644)
	_ = os.WriteFile(filepath.Join(run, LiveStop), nil, 0o644)
}

// selfUp makes a vessel folder and a copy of the test binary that live runs from; the copy
// stands in for the new binary when started as `live <dir>` (TestMain). Its folder and exe.
func selfUp(t *testing.T) (string, string) {
	dir := filepath.Join(t.TempDir(), "sea", "v")
	if err := os.MkdirAll(filepath.Join(dir, "run", "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "vessel.exe")
	if b, err := os.ReadFile(os.Args[0]); err != nil || os.WriteFile(exe, b, 0o755) != nil {
		t.Fatal(err)
	}
	oldExe, oldTick := liveExe, liveTick
	liveExe, liveTick = func() (string, error) { return exe, nil }, liveTickTest
	t.Cleanup(func() { liveExe, liveTick = oldExe, oldTick })
	return dir, exe
}

// waitFile waits until file f is there.
func waitFile(t *testing.T, f string, what string) {
	for deadline := time.Now().Add(10 * time.Second); !exists(f); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

// An idle live vessel whose binary file was replaced starts the new one (as vessel up) and
// exits; its lock is free for the new one, its waits and state stay.
func TestLiveRestarts(t *testing.T) {
	dir, exe := selfUp(t)
	run := filepath.Join(dir, "run")
	ta := newApp(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	vessel.SetState(dir, "waits")
	_ = os.WriteFile(filepath.Join(run, "waits.json"), []byte("[]"), 0o644)
	time.Sleep(3 * liveTickTest)
	if exists(filepath.Join(run, "restarted")) {
		t.Fatal("restarted on the same binary")
	}
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(exe, later, later)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	waitFile(t, filepath.Join(run, "restarted"), "the new binary was not started: "+ta.out.String())
	if b, _ := os.ReadFile(filepath.Join(run, "restarted")); string(b) != exe+" live "+dir || !strings.Contains(ta.out.String(), "restarted on new binary") {
		t.Errorf("started %q, out %q", b, ta.out.String())
	}
	if exists(filepath.Join(run, LiveLock)) || !exists(filepath.Join(run, "waits.json")) || !strings.HasSuffix(vessel.State(dir), " waits") {
		t.Errorf("lock left or waits/state gone: %q", vessel.State(dir))
	}
}

// A live vessel restarts on the path it watched, not on liveExe read again: after a tide moved
// the running file aside, on Linux that read gives the old file (vant, 14-23 Dec).
func TestLiveRestartsWatchedPath(t *testing.T) {
	dir, exe := selfUp(t)
	run := filepath.Join(dir, "run")
	old := exe + ".old"
	if b, err := os.ReadFile(exe); err != nil || os.WriteFile(old, b, 0o755) != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	liveExe = func() (string, error) { // the first read is the path it watches; later ones give the moved file
		if reads.Add(1) == 1 {
			return exe, nil
		}
		return old, nil
	}
	ta := newApp(t, "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ended := make(chan int)
	go func() { ended <- ta.main(ctx, []string{"live", dir}) }()
	waitFile(t, filepath.Join(run, LiveLock), "no live.lock")
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(exe, later, later)
	if code := <-ended; code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	waitFile(t, filepath.Join(run, "restarted"), "the new binary was not started: "+ta.out.String())
	if b, _ := os.ReadFile(filepath.Join(run, "restarted")); string(b) != exe+" live "+dir {
		t.Errorf("started %q, want the watched %q", b, exe+" live "+dir)
	}
}

// A busy live vessel whose binary is replaced during its turn restarts only after the turn.
func TestLiveRestartsAfterTurn(t *testing.T) {
	dir, exe := selfUp(t)
	run := filepath.Join(dir, "run")
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "VESSEL_LIVE_HELPER="+run, "VESSEL_LIVE_SWAP="+exe, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := os.WriteFile(filepath.Join(run, "inbox", "1.md"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := ta.main(ctx, []string{"live", dir, os.Args[0], "-test.run=TestLiveHelper$"}); code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if b, _ := os.ReadFile(filepath.Join(run, "heard")); string(b) != "restarted in the turn: false" {
		t.Errorf("heard %q, out %q", b, ta.out.String())
	}
	waitFile(t, filepath.Join(run, "restarted"), "not restarted after the turn: "+ta.out.String())
}

// A turn that moves the vessel's folder away (it ended and was archived) can: the live vessel
// holds no watch on it during the turn, and ends after it.
func TestLiveEnds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "v")
	run := filepath.Join(dir, "run")
	if err := os.MkdirAll(filepath.Join(run, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	ta := newApp(t, "")
	ta.app.environ = append(ta.app.environ, "VESSEL_LIVE_HELPER="+run, "VESSEL_LIVE_MOVE=1", "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := os.WriteFile(filepath.Join(run, "inbox", "1.md"), []byte("end"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := ta.main(ctx, []string{"live", dir, os.Args[0], "-test.run=TestLiveHelper"}); code != 0 {
		t.Fatalf("live ended with %d: %s", code, ta.err.String())
	}
	if _, err := os.Stat(dir + "-gone"); err != nil {
		t.Errorf("the folder was not moved: %v (out %q)", err, ta.out.String())
	}
}
