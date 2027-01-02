package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
)

// vesselBin is the real vessel command, built for the tests.
var vesselBin string

// TestMain lets the tests' own user in (they are not root). With PHONE_TEST_MAIN the test binary is the program.
func TestMain(m *testing.M) {
	peerUID = os.Getuid()
	if os.Getenv("PHONE_TEST_MAIN") != "" {
		main()
	}
	tmp, err := os.MkdirTemp("", "phone")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("OAR_HOME", filepath.Join(tmp, "oar"))
	vesselBin = filepath.Join(tmp, "vessel.exe")
	out, err := exec.Command("go", "build", "-o", vesselBin, "../../cmd/vessel").CombinedOutput()
	code := 1
	if err != nil {
		fmt.Printf("go build: %v\n%s", err, out)
	} else {
		code = m.Run()
	}
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

// lockedBuf is an output several goroutines write.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(b)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// vesselDir is the folder of a vessel whose person is Ada.
func vesselDir(t *testing.T) string {
	t.Helper()
	_, _ = os.ReadDir("../../internal/runner") // so go test's cache knows that a change there is a change here
	dir := filepath.Join(t.TempDir(), "phonetest")
	_ = os.MkdirAll(filepath.Join(dir, "run"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"phonetest\"\npurpose = \"p\"\nperson = \"Ada\"\n"), 0o644)
	return dir
}

// tell is the vessel's word to its person.
func tell(t *testing.T, dir, text string) {
	t.Helper()
	if err := msg.AppendVoice(filepath.Join(dir, "voice.log"), time.Now(), msg.Message{Kind: msg.Tell, From: "phonetest", To: "captain", Text: text}); err != nil {
		t.Fatal(err)
	}
}

func voice(dir string) []msg.Voice {
	vs, _, _ := msg.ReadVoice(filepath.Join(dir, "voice.log"), 0)
	return vs
}

func inbox(dir string) int {
	fs, _ := os.ReadDir(filepath.Join(dir, "run", "inbox"))
	return len(fs)
}

// pageAsk is a request as tailscale serve passes it on, with the headers in more over its own ("": none).
func pageAsk(p http.Handler, method, path, body string, more map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	h := map[string]string{"Host": "home.example.ts.net", "Tailscale-User-Login": "ada@example"}
	if method == "POST" {
		h["Origin"], h["Content-Type"] = "https://home.example.ts.net", "application/json"
	}
	for k, v := range more {
		h[k] = v
	}
	for k, v := range h {
		if k == "Host" {
			r.Host = v
		} else if v != "" {
			r.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func TestPageGuard(t *testing.T) {
	dir := vesselDir(t)
	p := newPage(t.Context(), dir, "ada@example", vesselBin, io.Discard)
	say := `{"id":"00000000-aaaa","text":"hi"}`
	for _, c := range []struct {
		name, method, path, body string
		more                     map[string]string
		code                     int
	}{
		{"page", "GET", "/", "", nil, 200},
		{"loopback with port", "GET", "/page.js", "", map[string]string{"Host": "127.0.0.1:8377"}, 200},
		{"no login", "GET", "/", "", map[string]string{"Tailscale-User-Login": ""}, 403},
		{"wrong login", "GET", "/events", "", map[string]string{"Tailscale-User-Login": "eve@example"}, 403},
		{"wrong login, no such path", "GET", "/x", "", map[string]string{"Tailscale-User-Login": "eve@example"}, 403},
		{"foreign host", "GET", "/", "", map[string]string{"Host": "evil.example"}, 403},
		{"foreign host that looks like it", "GET", "/", "", map[string]string{"Host": "ts.net.evil.example"}, 403},
		{"foreign origin", "POST", "/say", say, map[string]string{"Origin": "https://evil.example"}, 403},
		{"no origin", "POST", "/say", say, map[string]string{"Origin": ""}, 403},
		{"null origin", "POST", "/say", say, map[string]string{"Origin": "null"}, 403},
		{"form", "POST", "/say", say, map[string]string{"Content-Type": "text/plain"}, 415},
		{"too big", "POST", "/say", `{"id":"00000000-aaaa","text":"` + strings.Repeat("a", 16<<10) + `"}`, nil, 413},
		{"no id", "POST", "/say", `{"text":"hi"}`, nil, 400},
		{"no text", "POST", "/say", `{"id":"00000000-aaaa","text":" "}`, nil, 400},
	} {
		w := pageAsk(p, c.method, c.path, c.body, c.more)
		if w.Code != c.code || c.code != 200 && w.Body.Len() > 0 {
			t.Errorf("%s: %d %q, want %d", c.name, w.Code, w.Body, c.code)
		}
		if csp := w.Header().Get("Content-Security-Policy"); c.code == 200 && !strings.HasPrefix(csp, "default-src 'self'") {
			t.Errorf("%s: csp %q", c.name, csp)
		}
	}
	if len(voice(dir)) != 0 {
		t.Error("a refused POST reached the voice")
	}
}

// Bad settings are one plain line and exit 1.
func TestBadSettings(t *testing.T) {
	dir := t.TempDir()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	for _, c := range []struct {
		want string
		args []string
	}{
		{"not a loopback address", []string{"--addr", "0.0.0.0:8377"}},
		{"not a loopback address", []string{"--addr", "192.0.2.1:8377"}},
		{"not a loopback address", []string{"--addr", ":8377"}},
		{"--login is not set", []string{"--login", " "}},
		{"--dir", []string{"--dir", filepath.Join(dir, "none")}},
		{"--dir", []string{"--dir", ""}},
		{"--vessel", []string{"--vessel", "no-such-command"}},
		{"not defined", []string{"--nonsense"}},
		{"is not a flag", []string{"more"}},
		{ln.Addr().String(), []string{"--addr", ln.Addr().String()}},
	} {
		var out bytes.Buffer
		code := run(t.Context(), append([]string{"--addr", "127.0.0.1:0", "--login", "ada@example", "--dir", dir, "--vessel", vesselBin}, c.args...), &out)
		if s := out.String(); code != 1 || strings.Count(s, "\n") != 1 || !strings.HasPrefix(s, "phone: ") || !strings.Contains(s, c.want) {
			t.Errorf("%q: %d %q", c.args, code, s)
		}
	}
}

// Words go in whole by the channel phone, once for an id, also by a page that started anew.
func TestSayOnce(t *testing.T) {
	dir := vesselDir(t)
	for range 2 {
		p := newPage(t.Context(), dir, "ada@example", vesselBin, io.Discard)
		for range 2 {
			if w := pageAsk(p, "POST", "/say", `{"id":"00000000-aaaa","text":"--file ahoy\n\"there\" ❤"}`, nil); w.Code != 204 {
				t.Fatal(w.Code)
			}
		}
	}
	if vs := voice(dir); inbox(dir) != 1 || len(vs) != 1 || vs[0].About != "via phone" || vs[0].Text != "--file ahoy\n\"there\" ❤" {
		t.Errorf("inbox %d, voice %+v", inbox(dir), vs)
	}
}

// Words that could not be handed over are an error to the phone; the log has the status, not the words.
func TestSayFails(t *testing.T) {
	var log bytes.Buffer
	p := newPage(t.Context(), t.TempDir(), "ada@example", vesselBin, &log) // no vessel there
	if w := pageAsk(p, "POST", "/say", `{"id":"00000000-aaaa","text":"secret"}`, nil); w.Code != 500 {
		t.Error(w.Code)
	}
	if s := log.String(); strings.Count(s, "\n") != 1 || strings.Contains(s, "secret") {
		t.Errorf("log: %q", s)
	}
	if w := pageAsk(p, "GET", "/events", "", nil); w.Code != 502 {
		t.Error(w.Code)
	}
}

// phoneProgram is the program in this process for the vessel in dir, until stop.
func phoneProgram(t *testing.T, dir string) (addr string, log *lockedBuf, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	log = &lockedBuf{}
	ended := make(chan int, 1)
	go func() {
		ended <- run(ctx, []string{"--dir", dir, "--addr", "127.0.0.1:0", "--login", "ada@example", "--vessel", vesselBin}, log)
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if code := <-ended; code != 0 {
			t.Errorf("the program ended with %d", code)
		}
	})
	t.Cleanup(stop)
	return openedAt(t, log), log, stop
}

func openedAt(t *testing.T, log *lockedBuf) (addr string) {
	t.Helper()
	eventually(t, "the page opens", func() bool {
		_, rest, ok := strings.Cut(log.String(), "open at http://")
		addr, _, _ = strings.Cut(rest, "\n")
		return ok && strings.Contains(rest, "\n")
	})
	return addr
}

// stream is a phone's: event gives its next line of the conversation, ended is closed as it ends.
type stream struct {
	events chan [2]string // place, text
	ended  chan struct{}
	close  func()
}

func (s *stream) next(t *testing.T) [2]string {
	t.Helper()
	select {
	case e := <-s.events:
		return e
	case <-time.After(20 * time.Second):
		t.Fatal("no line came")
		return [2]string{}
	}
}

func openStream(t *testing.T, addr, after string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r, _ := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/events", nil)
	r.Header.Set("Tailscale-User-Login", "ada@example")
	r.Header.Set("Last-Event-ID", after)
	resp, err := new(http.Transport).RoundTrip(r)
	if err != nil || resp.StatusCode != 200 {
		t.Fatal(err, resp)
	}
	s := &stream{events: make(chan [2]string, 100), ended: make(chan struct{}), close: cancel}
	go func() {
		defer close(s.ended)
		defer resp.Body.Close()
		id := ""
		for sc := bufio.NewScanner(resp.Body); sc.Scan(); {
			if v, ok := strings.CutPrefix(sc.Text(), "id: "); ok {
				id = v
			} else if v, ok := strings.CutPrefix(sc.Text(), "data: {"); ok {
				var d struct{ Text string }
				_ = json.Unmarshal([]byte("{"+v), &d)
				s.events <- [2]string{id, d.Text}
			}
		}
	}()
	return s
}

// follows are the process ids of the follows of dir that run.
func follows(t *testing.T, dir string) (pids []string) {
	t.Helper()
	c := exec.Command("ps", "-eo", "pid=,args=")
	if runtime.GOOS == "windows" {
		c = exec.Command("powershell", "-NoProfile", "-Command", `Get-CimInstance Win32_Process -Filter "name='vessel.exe'" | ForEach-Object { "$($_.ProcessId) $($_.CommandLine)" }`)
	}
	out, err := c.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Fields(l); len(f) > 0 && strings.Contains(l, "--talk") && strings.Contains(l, dir) {
			pids = append(pids, f[0])
		}
	}
	return pids
}

func say(t *testing.T, addr, id, text string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"id": id, "text": text})
	r, _ := http.NewRequest("POST", "http://"+addr+"/say", bytes.NewReader(b))
	r.Header.Set("Tailscale-User-Login", "ada@example")
	r.Header.Set("Origin", "http://"+addr)
	r.Header.Set("Content-Type", "application/json")
	resp, err := new(http.Transport).RoundTrip(r)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatal(resp.Status)
	}
}

// A new phone gets the last 50 lines and then what comes; one that comes back goes on after the last
// it has. Each stream's follow ends with it, and all with the program; no content is logged.
func TestStream(t *testing.T) {
	dir := vesselDir(t)
	for i := range 60 {
		tell(t, dir, fmt.Sprintf("tell %d.", i))
	}
	addr, log, stop := phoneProgram(t, dir)
	s := openStream(t, addr, "")
	var place string
	for i := range 50 {
		e := s.next(t)
		if want := fmt.Sprintf("tell %d.", 10+i); e[1] != want {
			t.Fatalf("line %d is %q, want %q", i, e[1], want)
		}
		if i == 48 {
			place = e[0]
		}
	}
	tell(t, dir, "live one.")
	if e := s.next(t); e[1] != "live one." {
		t.Errorf("then %q", e)
	}
	again := openStream(t, addr, place)
	if a, b := again.next(t), again.next(t); a[1] != "tell 59." || b[1] != "live one." {
		t.Errorf("after %s: %q %q", place, a, b)
	}
	if n := len(follows(t, dir)); n != 2 {
		t.Errorf("%d follows for 2 streams", n)
	}
	s.close()
	eventually(t, "a closed stream's follow ends", func() bool { return len(follows(t, dir)) == 1 })
	stop()
	<-again.ended
	if pids := follows(t, dir); len(pids) != 0 {
		t.Errorf("follows left by the program: %q", pids)
	}
	if strings.Contains(log.String(), "tell") || strings.Contains(log.String(), "live one") {
		t.Errorf("content in the log: %s", log)
	}
}

// A follow that dies, or says nothing for pageDead, ends its stream; the next goes on after the last line.
func TestFollowDies(t *testing.T) {
	dir := vesselDir(t)
	tell(t, dir, "one")
	addr, _, stop := phoneProgram(t, dir)
	s := openStream(t, addr, "")
	place := s.next(t)[0]
	for _, pid := range follows(t, dir) {
		var n int
		_, _ = fmt.Sscan(pid, &n)
		if p, err := os.FindProcess(n); err != nil || p.Kill() != nil {
			t.Fatal("not killed:", pid)
		}
	}
	<-s.ended
	tell(t, dir, "two")
	s = openStream(t, addr, place)
	if e := s.next(t); e[1] != "two" {
		t.Errorf("after the death: %q", e)
	}
	stop()
	old := pageDead
	t.Cleanup(func() { pageDead = old })
	pageDead = 2 * time.Second // the follow beats each 10 s
	addr, _, _ = phoneProgram(t, dir)
	s = openStream(t, addr, place)
	_ = s.next(t)
	select {
	case <-s.ended:
	case <-time.After(8 * time.Second):
		t.Error("the stream of a silent follow goes on")
	}
	eventually(t, "the silent follow ends", func() bool { return len(follows(t, dir)) == 0 })
}

// The vessel goes down and up again under an open page: the same stream goes on, and words sent
// meanwhile wait in its inbox.
func TestVesselRestarts(t *testing.T) {
	dir := vesselDir(t)
	live := func() (down func()) {
		c := exec.Command(vesselBin, "live", dir, vesselBin, "help")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		down = sync.OnceFunc(func() { _ = c.Process.Kill(); _ = c.Wait() })
		t.Cleanup(down)
		eventually(t, "the vessel lives", func() bool { _, err := os.Stat(filepath.Join(dir, "run", "live.lock")); return err == nil })
		return down
	}
	down := live()
	addr, _, _ := phoneProgram(t, dir)
	s := openStream(t, addr, "")
	say(t, addr, "00000000-0001", "while up")
	if e := s.next(t); e[1] != "while up" {
		t.Errorf("%q", e)
	}
	down()
	_ = os.Remove(filepath.Join(dir, "run", "live.lock"))
	before := inbox(dir)
	say(t, addr, "00000000-0002", "while down")
	if e := s.next(t); e[1] != "while down" || inbox(dir) != before+1 {
		t.Errorf("%q, inbox %d, before %d", e, inbox(dir), before)
	}
	_ = live()
	tell(t, dir, "up again")
	if e := s.next(t); e[1] != "up again" {
		t.Errorf("%q", e)
	}
}

// No follow is left when the program is asked to end (not on Windows, where nothing can ask it here) or is killed.
func TestProgramEnds(t *testing.T) {
	for _, hard := range []bool{false, true} {
		if !hard && runtime.GOOS == "windows" {
			continue
		}
		dir := vesselDir(t)
		tell(t, dir, "one")
		log := &lockedBuf{}
		c := exec.Command(os.Args[0], "--dir", dir, "--addr", "127.0.0.1:0", "--login", "ada@example", "--vessel", vesselBin)
		c.Env, c.Stderr = append(os.Environ(), "PHONE_TEST_MAIN=1"), log
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Process.Kill() })
		_ = openStream(t, openedAt(t, log), "").next(t)
		if n := len(follows(t, dir)); n != 1 {
			t.Errorf("%d follows", n)
		}
		if hard {
			_ = c.Process.Kill()
			_ = c.Wait()
			eventually(t, "the follow of a killed program ends", func() bool { return len(follows(t, dir)) == 0 })
			continue
		}
		_ = c.Process.Signal(syscall.SIGTERM)
		if err := c.Wait(); err != nil {
			t.Error(err)
		}
		if pids := follows(t, dir); len(pids) != 0 {
			t.Errorf("follows left: %q", pids)
		}
	}
}

func TestSocketUID(t *testing.T) {
	const table = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:20B9 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 11 1 0000000000000000 100 0 0 10 0
   1: 0100007F:C001 0100007F:20B9 01 00000000:00000000 00:00000000 00000000     0        0 12 1 0000000000000000 20 4 30 10 -1
   2: 0100007F:20B9 0100007F:C001 01 00000000:00000000 00:00000000 00000000  1000        0 13 1 0000000000000000 20 4 30 10 -1
   3: 0100007F:C002 0100007F:20B9 01 00000000:00000000 00:00000000 00000000  1001        0 14 1 0000000000000000 20 4 30 10 -1
   4: 0100007F:C003 0100007F:20B9 06 00000000:00000000 03:00000000 00000000     0        0 0 3 0000000000000000
   5: 0100007F:C004 0100007F:20B9 01 00000000:00000000 00:00000000 00000000     0        0 0 1 0000000000000000 20 4 30 10 -1
   0: 00000000000000000000000001000000:C001 00000000000000000000000001000000:20B9 01 00000000:00000000 00:00000000 00000000  1002        0 15 1 0000000000000000 20 4 30 10 -1
   1: 0000000000000000FFFF00000100007F:C005 0000000000000000FFFF00000100007F:20B9 01 00000000:00000000 00:00000000 00000000  1003        0 16 1 0000000000000000 20 4 30 10 -1
   2: short
`
	for _, c := range []struct {
		name, local, remote string
		uid                 int
		ok                  bool
	}{
		{"root's", "127.0.0.1:49153", "127.0.0.1:8377", 0, true},
		{"another's", "127.0.0.1:49154", "127.0.0.1:8377", 1001, true},
		{"v6", "[::1]:49153", "[::1]:8377", 1002, true},
		{"v4 by a v6 socket", "127.0.0.1:49157", "127.0.0.1:8377", 1003, true},
		{"closed", "127.0.0.1:49155", "127.0.0.1:8377", 0, false},
		{"closed, still sending", "127.0.0.1:49156", "127.0.0.1:8377", 0, false},
		{"to another port", "127.0.0.1:49153", "127.0.0.1:8378", 0, false},
		{"not there", "127.0.0.1:50000", "127.0.0.1:8377", 0, false},
	} {
		if uid, ok := socketUID(table, netip.MustParseAddrPort(c.local), netip.MustParseAddrPort(c.remote)); uid != c.uid || ok != c.ok {
			t.Errorf("%s: %d %v", c.name, uid, ok)
		}
	}
}

// Only peerUID's connection gets in, and none that is closed (Linux); any other is 403, whatever it says.
func TestPeer(t *testing.T) {
	var log lockedBuf
	p := peerOnly(newPage(t.Context(), vesselDir(t), "ada@example", vesselBin, io.Discard), &log)
	if w := pageAsk(p, "GET", "/", "", nil); w.Code != 403 || w.Body.Len() != 0 || w.Header().Get("Connection") != "close" {
		t.Errorf("a connection not let in: %d %q", w.Code, w.Body)
	}
	if runtime.GOOS != "linux" {
		t.Skip("no check of the peer here")
	}
	own := peerUID
	defer func() { peerUID = own }()
	for uid, want := range map[int]int{own: 200, own + 1: 403} {
		peerUID = uid
		s := httptest.NewUnstartedServer(p)
		s.Config.ConnContext = withPeer
		s.Start()
		r, _ := http.NewRequest("GET", s.URL, nil)
		r.Header.Set("Tailscale-User-Login", "ada@example")
		resp, err := s.Client().Do(r)
		if err != nil || resp.StatusCode != want {
			t.Errorf("for %d: %v %v, want %d", uid, resp, err, want)
		}
		s.Close()
	}
	if want := fmt.Sprintf("its peer is uid %d, not %d", own, own+1); !strings.Contains(log.String(), want) {
		t.Errorf("the log does not say %q:\n%s", want, log.String())
	}
	peerUID = 0 // what a closed socket is listed as
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	here, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer here.Close()
	c.Close()
	if peerRefused(here) == "" {
		t.Error("a closed connection is let in")
	}
}

// The channel knows the vessel by its command alone.
func TestOutsideTheCore(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil || strings.Contains(string(out), "havluma/vessel/internal") || strings.Contains(string(out), "havluma/vessel\n") {
		t.Errorf("%v %s", err, out)
	}
}
