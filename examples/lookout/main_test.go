package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
)

func serve(t *testing.T, run open.Runner) *httptest.Server {
	t.Helper()
	return serveWith(t, run, &outbox{path: filepath.Join(t.TempDir(), "outbox.jsonl")})
}

func serveWith(t *testing.T, run open.Runner, ob *outbox) *httptest.Server {
	t.Helper()
	m, err := vessel.Read(".")
	if err != nil {
		t.Fatal(err)
	}
	open.Register("say", concurrentSay(run))
	open.Register("outbox", outboxKind(ob))
	mux, err := open.Frame{Dir: ".", Manifest: m, Env: func(k string) string { return map[string]string{"LOOKOUT_TOKEN": "t"}[k] }}.Handler()
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

func say(ts *httptest.Server, text string) (int, string, error) {
	req, _ := http.NewRequest("POST", ts.URL+"/say", strings.NewReader("[ask from the harbor]\n"+text))
	req.Header.Set("Authorization", "Bearer t")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), nil
}

// The lookout's manifest opens say with the token the owner's app already has.
func TestOpens(t *testing.T) {
	ts := serve(t, dryRunner(&watchLog{path: filepath.Join(t.TempDir(), "watch.log")}))
	if code, body, err := say(ts, "anything?"); err != nil || code != 200 {
		t.Fatalf("%d %s %v", code, body, err)
	}
}

// Two messages at once, while a watch round hangs on a slow workspace: both are answered.
func TestConcurrentSay(t *testing.T) {
	var arrived sync.WaitGroup
	arrived.Add(2)
	both := make(chan struct{})
	go func() { arrived.Wait(); close(both) }()
	run := func(ctx context.Context, line string) (string, error) {
		arrived.Done()
		select { // answers only when the other message is being answered too
		case <-both:
			return "seen: " + line, nil
		case <-time.After(5 * time.Second):
			return "", context.DeadlineExceeded
		}
	}
	ts := serve(t, run)

	hold := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-hold
	}))
	defer slow.Close()
	w, _ := fakeWatcher(t, slow.URL, slow.URL)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.run(ctx, time.Minute); close(done) }()
	defer func() { stop(); close(hold); <-done }()
	<-started // the watch round is under way and hangs

	var wg sync.WaitGroup
	errs := make(chan string, 2)
	for _, q := range []string{"what happened tonight?", "anything red?"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, body, err := say(ts, q); err != nil || code != 200 || !strings.Contains(body, "seen:") {
				errs <- body
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("not answered: %q", e)
	}
}

// fakeWatcher is a watcher on fake identity and workspace servers.
func fakeWatcher(t *testing.T, idURL, laURL string) (*watcher, *watchLog) {
	l := &watchLog{path: filepath.Join(t.TempDir(), "watch.log")}
	w, err := newWatcher(func(k string) string {
		return map[string]string{"LOOKOUT_WORKSPACE": "ws-1", "IDENTITY_ENDPOINT": idURL + "/msi/token", "IDENTITY_HEADER": "h"}[k]
	}, l, 15*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w.laAPI = laURL
	return w, l
}

func TestToken(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Write([]byte(`{"access_token":"tok","expires_on":"` + "9999999999" + `"}`))
	}))
	defer srv.Close()
	id := &identity{endpoint: srv.URL + "/msi/token", header: "secret-h", clientID: "cid", client: srv.Client()}
	for range 2 { // the second comes from the cache
		if tok, err := id.token(context.Background(), laResource); err != nil || tok != "tok" {
			t.Fatal(tok, err)
		}
	}
	q := got.URL.Query()
	if got.Method != "GET" || got.URL.Path != "/msi/token" || got.Header.Get("X-IDENTITY-HEADER") != "secret-h" ||
		q.Get("resource") != laResource || q.Get("api-version") != "2019-08-01" || q.Get("client_id") != "cid" {
		t.Fatalf("%s %s %v", got.Method, got.URL, got.Header)
	}
	if _, err := (&identity{client: srv.Client()}).token(context.Background(), laResource); err == nil {
		t.Fatal("no endpoint: want an error")
	}
}

// laFake answers each query by its first table name with rows; it checks the request's shape.
// A key of more than one word is query text instead: its rows answer only a query that holds
// every part of it (split by " && "), so a test can ask for a check's thresholds.
func laFake(t *testing.T, rows map[string]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		var in struct{ Query, Timespan string }
		json.NewDecoder(r.Body).Decode(&in)
		if r.Method != "POST" || r.URL.Path != "/v1/workspaces/ws-1/query" || r.Header.Get("Authorization") != "Bearer tok" ||
			r.Header.Get("Content-Type") != "application/json" || !strings.Contains(in.Timespan, "/") || in.Query == "" {
			t.Errorf("query shape: %s %s %v %+v", r.Method, r.URL, r.Header, in)
		}
		table := strings.Fields(in.Query)[0]
		answer := rows[table]
		for key, r := range rows {
			if !strings.Contains(key, " ") {
				continue
			}
			all := true
			for _, part := range strings.Split(key, " && ") {
				all = all && strings.Contains(in.Query, part)
			}
			if all {
				answer = r
			}
		}
		w.Write([]byte(`{"tables":[{"name":"PrimaryResult","columns":[{"name":"Name","type":"string"},{"name":"N","type":"long"},{"name":"Msg","type":"string"}],"rows":[` + answer + `]}]}`))
	}))
}

// A round writes ONE raw line (keys and counts, no message text) and hands it to the vessel.
func TestRound(t *testing.T) {
	rows := map[string]string{
		"AppRequests":   `["POST /api/orders 500",4,""]`,
		"AppExceptions": `["System.NullReferenceException at Shop.Orders.Place","2","Order 123456 for anna@example.com failed: abcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyzabcdefghijklmnopqrstuvwxyz"]`,
	}
	la := laFake(t, rows)
	defer la.Close()
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500) }))
	defer down.Close()
	w, l := fakeWatcher(t, la.URL, la.URL)
	w.urls = []string{down.URL}
	var got []string
	w.judge = func(ctx context.Context, line string) (string, error) { // the fake model
		got = append(got, line)
		return "quiet", nil
	}
	ctx := context.Background()

	w.round(ctx, time.Now())
	rows["AppRequests"] = `["POST /api/orders 500",12,""]`
	w.round(ctx, time.Now())
	if len(got) > 0 {
		t.Logf("the vessel got: %s", got[0])
	}
	lines := l.tail(20)
	if len(lines) != 2 || len(got) != 2 {
		t.Fatalf("want one line per round and one talk per round:\n%s\n%q", strings.Join(lines, "\n"), got)
	}
	for _, want := range []string{"round: 8 checks, 1 URLs · ", "5xx POST /api/orders 500: 4", "exception System.NullReferenceException at Shop.Orders.Place: 2", "down " + down.URL + ": 1"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("missing %q in %s", want, lines[0])
		}
	}
	if !strings.Contains(lines[1], "5xx POST /api/orders 500: 12") {
		t.Error(lines[1])
	}
	for i, line := range lines {
		if got[i] != "(round from watcher · prod) "+line {
			t.Errorf("the vessel got %q, the log has %q", got[i], line)
		}
		for _, bad := range []string{"Order #", "Order 1", "failed", "123456", "anna@", "<email>", "abcdefgh"} {
			if strings.Contains(line, bad) {
				t.Errorf("message text %q in %s", bad, line)
			}
		}
	}
	if got := rawRound(nil, 4, 0); got != "round: 4 checks, 0 URLs · nothing" {
		t.Error(got)
	}
}

// A round that brings nothing new (no key, or the keys of the last judged round with no count
// higher) is written to the log, marked skipped, and not handed to the vessel.
func TestRoundQuietSkip(t *testing.T) {
	rows := map[string]string{"AppExceptions": `["System.TimeoutException","3",""]`}
	la := laFake(t, rows)
	defer la.Close()
	w, l := fakeWatcher(t, la.URL, la.URL)
	n := 0
	w.judge = func(ctx context.Context, line string) (string, error) { n++; return "quiet", nil }
	ctx := context.Background()
	for i, c := range []struct {
		row   string
		judge bool
	}{
		{`["System.TimeoutException","3",""]`, true},  // new key
		{`["System.TimeoutException","2",""]`, false}, // same key, lower
		{`["System.TimeoutException","3",""]`, false}, // same as judged
		{`["System.TimeoutException","4",""]`, true},  // higher
		{``, false}, // nothing
		{`["System.TimeoutException","1",""],["System.IOException","1",""]`, true}, // a key more
		{``, false}, // nothing
		{`["System.TimeoutException","1",""],["System.IOException","1",""]`, true}, // back after a clean round
	} {
		rows["AppExceptions"] = c.row
		before := n
		line := w.round(ctx, time.Now())
		if (n > before) != c.judge || strings.HasSuffix(line, "· skipped (quiet)") == c.judge {
			t.Errorf("round %d: judged %v, want %v: %s", i, n > before, c.judge, line)
		}
	}
	if lines := l.tail(20); len(lines) != 8 || !strings.HasSuffix(lines[4], "round: 8 checks, 0 URLs · nothing · skipped (quiet)") {
		t.Fatal(strings.Join(lines, "\n"))
	}
}

// Slow requests: at least 5 in the window with a p95 of 3 s or more; the key has no ms in it.
func TestCheckSlow(t *testing.T) {
	la := laFake(t, map[string]string{"AppRequests && percentile(DurationMs, 95) by Name && N >= 5 and P95 >= 3000 && Msg = strcat(\"p95 \"": `["GET /api/orders",7,"p95 4200ms"]`})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), time.Now())
	if !strings.Contains(got, "slow GET /api/orders: 7") || strings.Contains(got, "4200") {
		t.Fatal(got)
	}
}

// Slow dependencies: by type and target, at least 5 with a p95 of 5 s or more.
func TestCheckSlowDep(t *testing.T) {
	la := laFake(t, map[string]string{"AppDependencies && percentile(DurationMs, 95) by Name = strcat(Type, \" \", Target) && N >= 5 and P95 >= 5000": `["SQL shop-db",9,"p95 6100ms"]`})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), time.Now())
	if !strings.Contains(got, "slowdep SQL shop-db: 9") {
		t.Fatal(got)
	}
}

// 4xx bursts: 400-499 without 401, by name and code, only 50 or more in the window.
func TestCheck4xx(t *testing.T) {
	la := laFake(t, map[string]string{"AppRequests && between (400 .. 499) && != 401 && by Name = strcat(Name, \" \", ResultCode) && N >= 50": `["GET /api/members 404",63,""]`})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), time.Now())
	if !strings.Contains(got, "4xx GET /api/members 404: 63") {
		t.Fatal(got)
	}
}

// jobFake is a workspace that answers only the jobfail query (by its JobName_s), with row, and
// keeps the timespan of every query by the query's first words.
func jobFake(t *testing.T, row string, spans map[string]string) *httptest.Server {
	var mu sync.Mutex
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		var in struct{ Query, Timespan string }
		json.NewDecoder(r.Body).Decode(&in)
		answer := ""
		key := strings.Join(strings.Fields(in.Query)[:4], " ")
		if strings.Contains(in.Query, `"JobName_s"`) {
			answer, key = row, "jobfail"
		}
		mu.Lock()
		spans[key] = in.Timespan
		mu.Unlock()
		w.Write([]byte(`{"tables":[{"name":"PrimaryResult","columns":[{"name":"Name","type":"string"},{"name":"N","type":"long"},{"name":"Msg","type":"string"}],"rows":[` + answer + `]}]}`))
	}))
}

// A Container App job that fails every run and completes none: key jobfail <job>, the failed
// runs as the count, over the last 48 h (not since the last round, as the other checks).
func TestCheckJobFail(t *testing.T) {
	spans := map[string]string{}
	la := jobFake(t, `["job-nightly-export",28,"started 28, completed 0, failed 28 in 48h"]`, spans)
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	w.since = now.Add(-15 * time.Minute)
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), now)
	want := "] round: 8 checks, 0 URLs · jobfail job-nightly-export: 28"
	if !strings.HasPrefix(got, "(round from watcher · prod) ") || !strings.HasSuffix(got, want) {
		t.Fatalf("the vessel got\n%s\nwant\n%s", got, want)
	}
	if s := spans["jobfail"]; s != "2026-12-12T12:00:00Z/2026-12-14T12:00:00Z" {
		t.Fatalf("jobfail timespan %q, want the 48 h before now", s)
	}
	if s := spans["ContainerAppSystemLogs_CL | extend R"]; s != "2026-12-14T11:45:00Z/2026-12-14T12:00:00Z" {
		t.Fatalf("system timespan %q, want since the last round", s)
	}
}

// A jobfail key that stays true goes in a round once per 24 h, not every 15 minutes.
func TestJobFailOncePerDay(t *testing.T) {
	la := jobFake(t, `["job-nightly-export",28,""]`, map[string]string{})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	t0 := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	w.since = t0.Add(-15 * time.Minute)
	var got []string // the round lines, judged or skipped (quiet)
	w.judge = func(ctx context.Context, line string) (string, error) { return "quiet", nil }
	for _, at := range []time.Duration{0, 15 * time.Minute, 23*time.Hour + 45*time.Minute, 24 * time.Hour} {
		got = append(got, w.round(context.Background(), t0.Add(at)))
	}
	key := "jobfail job-nightly-export: 28"
	if len(got) != 4 {
		t.Fatalf("%d rounds: %q", len(got), got)
	}
	for i, want := range []bool{true, false, false, true} {
		if strings.Contains(got[i], key) != want {
			t.Errorf("round %d: want %q in it %v: %s", i, key, want, got[i])
		}
	}
}

// A model that fails is an unsure line; the watcher goes on with the next round.
func TestJudgeError(t *testing.T) {
	la := laFake(t, map[string]string{"AppRequests": `["POST /api/orders 500",4,""]`}) // a key: not quiet
	defer la.Close()
	w, l := fakeWatcher(t, la.URL, la.URL)
	calls := make(chan struct{}, 10)
	n := 0
	w.judge = func(ctx context.Context, line string) (string, error) {
		n++
		calls <- struct{}{}
		if n == 1 {
			return "", errors.New("oar: model 529 overloaded")
		}
		return "quiet", nil
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.run(ctx, time.Millisecond); close(done) }()
	for range 2 {
		select {
		case <-calls:
		case <-time.After(5 * time.Second):
			t.Fatal("no next round after a model error")
		}
	}
	stop()
	<-done
	lines := l.tail(20)
	if len(lines) < 3 || !strings.Contains(lines[0], "round: ") || !strings.Contains(lines[1], "[unsure from lookout · prod] could not judge the round: oar: model 529 overloaded") ||
		!strings.Contains(lines[2], "round: ") {
		t.Fatal(strings.Join(lines, "\n"))
	}
}

// A round's talk and a /say talk never run at the same time; says still run beside each other.
func TestRoundAloneFromSay(t *testing.T) {
	var mu sync.Mutex
	says, rounds, bad, maxSays := 0, 0, 0, 0
	model := func(ctx context.Context, line string) (string, error) {
		round := strings.HasPrefix(line, "(round from watcher")
		mu.Lock()
		if round {
			rounds++
		} else {
			says++
			maxSays = max(maxSays, says)
		}
		if rounds > 1 || (rounds > 0 && says > 0) {
			bad++
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		if round {
			rounds--
		} else {
			says--
		}
		mu.Unlock()
		return "ok", nil
	}
	mem := &memory{}
	ts := serve(t, mem.shared(model))
	la := laFake(t, map[string]string{})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	w.judge = mem.alone(model)

	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, body, err := say(ts, fmt.Sprint("anything? ", i)); err != nil || code != 200 {
				t.Errorf("%d %s %v", code, body, err)
			}
		}()
	}
	for range 4 {
		w.round(context.Background(), time.Now())
	}
	wg.Wait()
	if bad != 0 {
		t.Fatalf("%d talks overlapped a round", bad)
	}
	if maxSays < 2 {
		t.Logf("says never overlapped each other this run (max %d)", maxSays)
	}
}

func TestClean(t *testing.T) {
	for in, want := range map[string]string{
		"Order 123456 failed at 12:30":                          "Order # failed at 12:30",
		"user a.b@c.se id 00000000-0000-0000-0000-000000000001": "user <email> id #",
		"x\n  y 2026":                                 "x y #",
		"call 12 34 56 78 or 070-123.45.67":           "call # or #",
		"card 1234 5678 9012 3456 ok":                 "card # ok",
		"from Anna Svensson <anna@example.com> today": "from <email> today",
		`by "Svensson, Anna" anna@example.com`:        "by <email>",
		"to anna@example.com (Anna Svensson) now":     "to <email> now",
		"GET /api/orders 500 at 12:30, v2 3":          "GET /api/orders 500 at 12:30, v2 3",
	} {
		if got := clean(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	if got := clean(strings.Repeat("é", 100)); len([]rune(got)) != 80 {
		t.Fatal(len([]rune(got)))
	}
}

func TestProbe(t *testing.T) {
	codes := map[string]int{"/ok": 200, "/moved": 302, "/broken": 500}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			time.Sleep(time.Second)
		}
		if r.URL.Path == "/moved" {
			w.Header().Set("Location", "/broken")
		}
		w.WriteHeader(max(codes[r.URL.Path], 200))
	}))
	defer srv.Close()
	w, _ := fakeWatcher(t, srv.URL, srv.URL)
	w.up.Timeout = 200 * time.Millisecond
	for path, wantDown := range map[string]bool{"/ok": false, "/moved": false, "/broken": true, "/slow": true} {
		f, down := w.probe(context.Background(), srv.URL+path)
		if down != wantDown {
			t.Errorf("%s: down=%v %+v", path, down, f)
		}
	}
	if f, _ := w.probe(context.Background(), srv.URL+"/slow"); !strings.Contains(f.msg, "within 5 s") {
		t.Error(f.msg)
	}
}

func TestIssues(t *testing.T) {
	var calls []string
	var bodies []string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		switch {
		case r.Method == "GET" && r.URL.Path == "/repos/acme/api/issues":
			if r.URL.Query().Get("labels") != "lookout" || r.Header.Get("Authorization") != "Bearer gh" {
				t.Errorf("list: %v %v", r.URL, r.Header)
			}
			w.Write([]byte(`[{"number":7,"title":"lookout: 5xx POST /x 500"}]`))
		case r.Method == "GET" && strings.Contains(r.URL.Path, "/issues/"):
			w.Write([]byte(`{"state":"open"}`))
		case r.Method == "GET":
			w.Write([]byte(`[]`))
		case r.URL.Path == "/repos/acme/test/issues":
			w.Write([]byte(`{"number":1}`))
		default:
			w.Write([]byte(`{}`))
		}
	}))
	defer gh.Close()
	is := &issuer{api: gh.URL, token: "gh", repo: "acme/test", routes: routesOf("5xx=acme/api, x"), system: "acme prod", client: gh.Client()}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	secret := "Refund for Anna Svensson 12 34 56 78 failed"
	is.file(ctx, finding{key: "5xx POST /x 500", count: 3}, t0)                            // open issue: a comment
	is.file(ctx, finding{key: "exception E", count: 2, msg: secret}, t0)                   // a new issue in the default repo
	is.file(ctx, finding{key: "exception E", count: 9, msg: secret}, t0.Add(time.Hour))    // within 24 h: no comment
	is.file(ctx, finding{key: "exception E", count: 2, msg: secret}, t0.Add(25*time.Hour)) // a day later: a comment
	want := "GET /repos/acme/api/issues|GET /repos/acme/api/issues/7|POST /repos/acme/api/issues/7/comments|GET /repos/acme/test/issues|POST /repos/acme/test/issues|" +
		"GET /repos/acme/test/issues/1|GET /repos/acme/test/issues/1|POST /repos/acme/test/issues/1/comments"
	if got := strings.Join(calls, "|"); got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
	if !strings.Contains(bodies[4], `"labels":["lookout"]`) || !strings.Contains(bodies[7], "Seen again: 2 this round (last comment: 2)") {
		t.Fatal(bodies)
	}
	for _, b := range bodies {
		if strings.Contains(b, "Anna") || strings.Contains(b, "Refund") {
			t.Fatal("message text to GitHub: " + b)
		}
	}
}

// Item 1: what goes to GitHub is system, signature, count, first/last seen and the hint; never
// the message, cleaned or not.
func TestIssueNoMessageText(t *testing.T) {
	fg := &fakeGitHub{state: map[int]string{}}
	is := &issuer{repo: "acme/test", system: "acme prod", gh: fg}
	t0 := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	f := finding{key: "exception AppExceptions NullReferenceException at RefundService.Resolve", count: 4,
		msg: clean("Refund for Anna Svensson <anna@example.com> card 1234 5678 9012 3456 failed")}
	if err := is.file(context.Background(), f, t0); err != nil {
		t.Fatal(err)
	}
	if err := is.file(context.Background(), f, t0.Add(25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(fg.calls) != 2 {
		t.Fatal(fg.calls)
	}
	for _, body := range fg.bodies {
		for _, want := range []string{"system: acme prod", "signature: `" + f.key + "`", "count this round: 4", "first seen: 2026-12-11 03:00 UTC", issueHint} {
			if !strings.Contains(body, want) {
				t.Errorf("missing %q in %s", want, body)
			}
		}
		for _, bad := range []string{"Refund for", "Anna", "Svensson", "<email>", "failed", f.msg} {
			if strings.Contains(body, bad) {
				t.Errorf("message text %q in %s", bad, body)
			}
		}
	}
	if !strings.Contains(fg.bodies[1], "last seen: 2026-12-12 04:00 UTC") {
		t.Error(fg.bodies[1])
	}
}

// fakeGitHub is the GitHub the filer sees in tests.
type fakeGitHub struct {
	mu     sync.Mutex
	state  map[int]string // issue -> open/closed
	next   int
	calls  []string
	bodies []string
}

func (g *fakeGitHub) openIssues(ctx context.Context, repo string) (map[string]int, error) {
	return map[string]int{}, nil
}

func (g *fakeGitHub) issueState(ctx context.Context, repo string, n int) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if s, ok := g.state[n]; ok {
		return s, nil
	}
	return "", fmt.Errorf("no issue %d", n)
}

func (g *fakeGitHub) create(ctx context.Context, repo, title, body string) (int, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	g.state[g.next] = "open"
	g.calls = append(g.calls, fmt.Sprintf("create %d", g.next))
	g.bodies = append(g.bodies, body)
	return g.next, nil
}

func (g *fakeGitHub) comment(ctx context.Context, repo string, n int, body string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, fmt.Sprintf("comment %d", n))
	g.bodies = append(g.bodies, body)
	return nil
}

// Item 2: a key that flaps (absent a round, back) comments at most once per 24 h, also after a
// restart (the time is kept in memory.md).
func TestIssueFlapping(t *testing.T) {
	fg := &fakeGitHub{state: map[int]string{}}
	mem := &memory{path: filepath.Join(t.TempDir(), "memory.md")}
	is := &issuer{repo: "o/r", gh: fg, mem: mem}
	t0 := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	k := "5xx POST /x 500"
	for i, c := range []int{5, 5, 5, 20, 5} { // back every 15 min, once 4×: still no comment within the day
		is.file(ctx, finding{key: k, count: c}, t0.Add(time.Duration(i)*15*time.Minute))
	}
	if got := strings.Join(fg.calls, ","); got != "create 1" {
		t.Fatal(got)
	}
	is = &issuer{repo: "o/r", gh: fg, mem: mem} // a restart: what was commented when is in memory.md
	is.file(ctx, finding{key: k, count: 5}, t0.Add(23*time.Hour))
	is.file(ctx, finding{key: k, count: 5}, t0.Add(24*time.Hour))
	is.file(ctx, finding{key: k, count: 50}, t0.Add(25*time.Hour))
	is.file(ctx, finding{key: k, count: 5}, t0.Add(48*time.Hour))
	if got := strings.Join(fg.calls, ","); got != "create 1,comment 1,comment 1" {
		t.Fatal(got)
	}
	b, _ := os.ReadFile(mem.path)
	if !strings.Contains(string(b), `"lastCommentUtc":"2026-12-13T00:00:00Z"`) || !strings.Contains(string(b), `"lastCount":5`) {
		t.Fatal(string(b))
	}
}

// Item 3: a closed issue is forgotten before commenting; the key is filed as new.
func TestIssueClosed(t *testing.T) {
	fg := &fakeGitHub{state: map[int]string{}}
	is := &issuer{repo: "o/r", gh: fg}
	t0 := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	ctx := context.Background()
	is.file(ctx, finding{key: "exception E", count: 2}, t0)
	fg.state[1] = "closed" // someone fixed it and closed it
	if err := is.file(ctx, finding{key: "exception E", count: 2}, t0.Add(30*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fg.calls, ","); got != "create 1,create 2" {
		t.Fatal(got)
	}
	if !strings.Contains(fg.bodies[1], "first seen: 2027-01-10 00:00 UTC") {
		t.Fatal(fg.bodies[1])
	}
	var e issueMem
	is.mem.issues(func(m map[string]issueMem) { e = m["exception E"] })
	if e.Number != 2 {
		t.Fatalf("%+v", e)
	}
}

// failGitHub fails every create.
type failGitHub struct{ fakeGitHub }

func (g *failGitHub) create(ctx context.Context, repo, title, body string) (int, error) {
	return 0, errors.New("POST /repos/o/r/issues: 403 Forbidden")
}

// The rounds file a key held 2 consecutive rounds or more, at most 5 per round; a key missing
// from a round starts again; a filing error is an unsure line and the round goes on.
func TestRoundFilesHeldKeys(t *testing.T) {
	const q5xx = "AppRequests && toint(ResultCode) >= 500"
	rows := map[string]string{}
	la := laFake(t, rows)
	defer la.Close()
	w, l := fakeWatcher(t, la.URL, la.URL)
	fg := &fakeGitHub{state: map[int]string{}}
	w.issues = &issuer{repo: "o/r", gh: fg}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	round := func(i int, row string) int {
		rows[q5xx] = row
		before := len(fg.calls)
		w.round(ctx, t0.Add(time.Duration(i)*15*time.Minute))
		n := 0
		for _, c := range fg.calls[before:] {
			if strings.HasPrefix(c, "create") {
				n++
			}
		}
		return n
	}
	x := `["POST /x 500",3,""]`
	for i, c := range []struct {
		row     string
		creates int
	}{
		{x, 0},  // first round: not yet
		{x, 1},  // held 2 rounds: filed
		{x, 0},  // round 3: its issue is open, no new one
		{"", 0}, // gone: starts again
	} {
		if got := round(i, c.row); got != c.creates {
			t.Fatalf("round %d: %d creates, want %d (%v)", i+1, got, c.creates, fg.calls)
		}
	}
	fg.state[1] = "closed" // so a new file would create again
	if got := round(4, x); got != 0 {
		t.Fatalf("first round back: %d creates, want 0 (the count started again)", got)
	}
	if got := round(5, x); got != 1 {
		t.Fatalf("second round back: %d creates, want 1", got)
	}

	// 7 keys held 2 rounds: 5 filed, not 7.
	w.held = nil
	var seven []string
	for i := range 7 {
		seven = append(seven, fmt.Sprintf(`["POST /k%d 500",1,""]`, i))
	}
	round(6, strings.Join(seven, ","))
	before := len(fg.calls)
	round(7, strings.Join(seven, ","))
	if got := len(fg.calls) - before; got != 5 {
		t.Fatalf("%d file calls for 7 held keys, want 5: %v", got, fg.calls[before:])
	}

	// a filing error: an unsure line, the round still writes its line
	w.issues = &issuer{repo: "o/r", gh: &failGitHub{fakeGitHub{state: map[int]string{}}}}
	w.held = map[string]int{"5xx POST /x 500": 1}
	round(8, x)
	lines := l.tail(2)
	if len(lines) != 2 || !strings.Contains(lines[0], "round: ") || !strings.Contains(lines[1], "[unsure from lookout · prod] could not file an issue: POST /repos/o/r/issues: 403 Forbidden") {
		t.Fatal(strings.Join(lines, "\n"))
	}
}

// A jobfail key (a check with a span) counts only the rounds it is put in; the rounds the 24 h
// rule keeps it out neither count nor start it again: filed on the next day's round.
func TestRoundFilesSpanKey(t *testing.T) {
	la := jobFake(t, `["job-x",3,""]`, map[string]string{})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	fg := &fakeGitHub{state: map[int]string{}}
	w.issues = &issuer{repo: "o/r", gh: fg}
	t0 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	for _, at := range []time.Duration{0, 15 * time.Minute, 12 * time.Hour} {
		w.round(context.Background(), t0.Add(at))
	}
	if len(fg.calls) != 0 || w.held["jobfail job-x"] != 1 {
		t.Fatalf("%v %v", fg.calls, w.held)
	}
	w.round(context.Background(), t0.Add(24*time.Hour))
	if got := strings.Join(fg.calls, ","); got != "create 1" {
		t.Fatal(got)
	}
}

// Five keys already filed (held longest) do not starve a newly held key: it is created.
func TestFileHeldNewNotStarved(t *testing.T) {
	fg := &fakeGitHub{state: map[int]string{}}
	is := &issuer{repo: "o/r", gh: fg}
	w := &watcher{issues: is}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	cur := map[string]finding{}
	w.held = map[string]int{}
	for i := range 5 {
		f := finding{key: fmt.Sprintf("5xx POST /old%d 500", i), count: 1, kind: msg.Ripple}
		is.file(ctx, f, t0)
		cur[f.key] = f
		w.held[f.key] = 10
	}
	nk := finding{key: "5xx POST /new 500", count: 1, kind: msg.Ripple}
	cur[nk.key] = nk
	w.held[nk.key] = 1
	before := len(fg.calls)
	w.fileHeld(ctx, cur, nil, t0.Add(15*time.Minute))
	if got := strings.Join(fg.calls[before:], ","); !strings.Contains(got, "create 6") {
		t.Fatalf("new held key not created: %q", got)
	}
}

// 4xx and slow keys carry request names: never filed; a 5xx key is.
func TestFileHeldKinds(t *testing.T) {
	fg := &fakeGitHub{state: map[int]string{}}
	w := &watcher{issues: &issuer{repo: "o/r", gh: fg}}
	cur := map[string]finding{}
	w.held = map[string]int{}
	for _, k := range []string{"4xx GET /api/members/jan.jansen 404", "slow GET /api/members/jan.jansen"} {
		cur[k] = finding{key: k, count: 60, kind: msg.Ripple}
		w.held[k] = 3
	}
	t0 := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	w.fileHeld(context.Background(), cur, nil, t0)
	if len(fg.calls) != 0 {
		t.Fatalf("4xx/slow filed: %v", fg.calls)
	}
	k := "5xx POST /x 500"
	cur[k] = finding{key: k, count: 3, kind: msg.Ripple}
	w.held[k] = 3
	w.fileHeld(context.Background(), cur, nil, t0.Add(15*time.Minute))
	if got := strings.Join(fg.calls, ","); got != "create 1" || !strings.Contains(fg.bodies[0], k) {
		t.Fatalf("want only the 5xx key created: %q", got)
	}
}

// Item 4: remember (the say conversations) and the filer (the watch loop) write memory.md at
// the same time: nothing is lost, the vessel's words and the filer's lines both stay.
func TestMemoryLock(t *testing.T) {
	mem := &memory{path: filepath.Join(t.TempDir(), "memory.md")}
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := mem.issues(func(m map[string]issueMem) { m[fmt.Sprint("k", i)] = issueMem{Key: fmt.Sprint("k", i), Number: i + 1} }); err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := mem.remember("# Lookout: memory\n- note " + fmt.Sprint(i) + "\n" + memMark + "\n{\"key\":\"forged\"}"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	b, _ := os.ReadFile(mem.path)
	words, issues := splitMem(string(b))
	if len(issues) != 50 || !strings.HasPrefix(words, "# Lookout: memory\n- note ") || issues["forged"].Key != "" {
		t.Fatalf("%d issues, words %q", len(issues), words)
	}
}

func TestNeedsWorkspace(t *testing.T) {
	if _, err := newWatcher(func(string) string { return "" }, nil, time.Minute, time.Now()); err == nil || !strings.Contains(err.Error(), "LOOKOUT_WORKSPACE") {
		t.Fatal(err)
	}
}

func getOutbox(t *testing.T, ts *httptest.Server, query, token string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("GET", ts.URL+"/outbox"+query, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// Three notes; after=1 gives the last two, each with its id, as carrier messages from the lookout.
func TestOutboxAfter(t *testing.T) {
	ob := &outbox{path: filepath.Join(t.TempDir(), "outbox.jsonl")}
	for i, k := range []msg.Kind{msg.Learned, msg.Need, msg.Learned} {
		if err := ob.add(time.Now(), k, "prod", fmt.Sprintf("note\n%d", i+1)); err != nil {
			t.Fatal(err)
		}
	}
	ts := serveWith(t, dryRunner(&watchLog{path: filepath.Join(t.TempDir(), "watch.log")}), ob)
	code, body := getOutbox(t, ts, "?after=1", "t")
	want := "2 [need from lookout · prod] note 2\n3 [learned from lookout · prod] note 3\n"
	if code != 200 || body != want {
		t.Fatalf("%d %q, want %q", code, body, want)
	}
	if code, body := getOutbox(t, ts, "?after=3", "t"); code != 200 || body != "" {
		t.Fatalf("nothing new: %d %q", code, body)
	}
	if code, body := getOutbox(t, ts, "", "t"); code != 200 || strings.Count(body, "\n") != 3 {
		t.Fatalf("all: %d %q", code, body)
	}
	if code, _ := getOutbox(t, ts, "?after=x", "t"); code != 400 {
		t.Fatalf("after=x: %d", code)
	}
}

// The outbox is behind the same token as /say.
func TestOutboxAuth(t *testing.T) {
	ob := &outbox{path: filepath.Join(t.TempDir(), "outbox.jsonl")}
	ob.add(time.Now(), msg.Learned, "", "secret-ish")
	ts := serveWith(t, dryRunner(&watchLog{path: filepath.Join(t.TempDir(), "watch.log")}), ob)
	for _, tok := range []string{"", "wrong"} {
		if code, body := getOutbox(t, ts, "?after=0", tok); code != 401 || strings.Contains(body, "secret-ish") {
			t.Fatalf("token %q: %d %q", tok, code, body)
		}
	}
}

// The outbox keeps the last maxNotes notes; ids go on growing.
func TestOutboxCap(t *testing.T) {
	ob := &outbox{path: filepath.Join(t.TempDir(), "outbox.jsonl")}
	for i := range maxNotes + 5 {
		if err := ob.add(time.Now(), msg.Learned, "", fmt.Sprint("n", i)); err != nil {
			t.Fatal(err)
		}
	}
	ns := ob.readLocked()
	if len(ns) != maxNotes || ns[0].ID != 6 || ns[len(ns)-1].ID != maxNotes+5 {
		t.Fatalf("%d notes, ids %d..%d", len(ns), ns[0].ID, ns[len(ns)-1].ID)
	}
}

// A new process on the same folder (a new outbox on the same file) keeps the notes and their ids.
func TestOutboxRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "outbox.jsonl")
	first := &outbox{path: path}
	first.add(time.Now(), msg.Learned, "", "one")
	first.add(time.Now(), msg.Learned, "", "two")
	again := &outbox{path: path}
	if err := again.add(time.Now(), msg.Need, "", "three"); err != nil {
		t.Fatal(err)
	}
	ts := serveWith(t, dryRunner(&watchLog{path: filepath.Join(t.TempDir(), "watch.log")}), again)
	if code, body := getOutbox(t, ts, "?after=0", "t"); code != 200 || !strings.HasPrefix(body, "1 [learned from lookout] one\n") || !strings.HasSuffix(body, "3 [need from lookout] three\n") {
		t.Fatalf("%d %q", code, body)
	}
}

// What the vessel's say tool says goes to voice.log as before and to the outbox.
func TestSayToolFillsOutbox(t *testing.T) {
	m, err := vessel.Read(".")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ob := &outbox{path: filepath.Join(dir, "outbox.jsonl")}
	tools := vessel.Tools(dir, m, nil, nil)
	sayToOutbox(tools, ob)
	for _, tl := range tools {
		if tl.Def.Name == "say" {
			if _, err := tl.Run(context.Background(), []byte(`{"kind":"learned","about":"prod","text":"5xx x14 since 03:12"}`)); err != nil {
				t.Fatal(err)
			}
		}
	}
	ns := ob.readLocked()
	if len(ns) != 1 || ns[0].line() != "1 [learned from lookout · prod] 5xx x14 since 03:12" {
		t.Fatalf("%+v", ns)
	}
	if v, _ := os.ReadFile(filepath.Join(dir, "voice.log")); !strings.Contains(string(v), "5xx x14") {
		t.Fatalf("voice: %q", v)
	}
}
