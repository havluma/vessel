package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testDB = "/subscriptions/s-1/resourceGroups/rg/providers/Microsoft.Sql/servers/srv/databases/db"

// armFake answers the identity (a token of its own for management.azure.com) and the metrics API like Azure
// Monitor does, each metric with the given 5-minute points ({"timeStamp":..,"maximum":..,"total":..}
// objects; it reads the map at each request); like Azure it answers only the points whose 5 minutes
// overlap the asked timespan. It checks the request's shape and counts the metrics requests.
func armFake(t *testing.T, points map[string]string, calls *int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			if got := r.URL.Query().Get("resource"); got == armResource {
				w.Write([]byte(`{"access_token":"armtok","expires_on":"9999999999"}`))
				return
			}
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		*calls++
		q := r.URL.Query()
		if r.Method != "GET" || r.URL.Path != testDB+"/providers/Microsoft.Insights/metrics" || r.Header.Get("Authorization") != "Bearer armtok" ||
			q.Get("api-version") != "2023-10-01" || q.Get("interval") != "PT5M" || q.Get("aggregation") != "Maximum,Total" ||
			!strings.Contains(q.Get("timespan"), "/") || q.Get("metricnames") != "cpu_percent,deadlock,connection_failed,workers_percent" {
			t.Errorf("metrics shape: %s %s %v", r.Method, r.URL, r.Header)
		}
		span := strings.SplitN(q.Get("timespan"), "/", 2)
		from, err1 := time.Parse(time.RFC3339, span[0])
		to, err2 := time.Parse(time.RFC3339, span[len(span)-1])
		var vs []string
		for _, name := range strings.Split(q.Get("metricnames"), ",") {
			var ps []string
			for _, p := range splitPoints(points[name]) {
				var pt struct {
					TimeStamp string `json:"timeStamp"`
				}
				json.Unmarshal([]byte(p), &pt)
				if at, err := time.Parse(time.RFC3339, pt.TimeStamp); err == nil && err1 == nil && err2 == nil &&
					(!at.Add(5*time.Minute).After(from) || !at.Before(to)) {
					continue
				}
				ps = append(ps, p)
			}
			vs = append(vs, `{"name":{"value":"`+name+`"},"unit":"Percent","timeseries":[{"metadatavalues":[],"data":[`+strings.Join(ps, ",")+`]}]}`)
		}
		w.Write([]byte(`{"cost":0,"interval":"PT5M","value":[` + strings.Join(vs, ",") + `]}`))
	}))
}

// splitPoints splits "{..},{..}" into its objects (the points have no nested objects).
func splitPoints(s string) []string {
	var out []string
	for _, p := range strings.SplitAfter(s, "}") {
		if p = strings.Trim(p, ", "); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// metricsNow is the tests' round time: 3.5 minutes after a 5-minute mark, so the point at 12:00 is the
// newest closed one (12:05 <= now-3m) and the one at 12:05 is still open.
var metricsNow = time.Date(2026, 12, 11, 12, 8, 30, 0, time.UTC)

// at is one point at the given clock time (on metricsNow's day) with the given values.
func at(hm string, vals string) string {
	ts, _ := time.Parse("2006-01-02 15:04", "2026-12-11 "+hm)
	if vals != "" {
		vals = "," + vals
	}
	return `{"timeStamp":"` + ts.UTC().Format(time.RFC3339) + `"` + vals + `}`
}

// closedPoints are the given values as the newest closed points before metricsNow (at most 3 fit in
// the 15 minutes read), the last at 12:00.
func closedPoints(vals ...string) string {
	clock := []string{"11:50", "11:55", "12:00"}[3-len(vals):]
	var ps []string
	for i, v := range vals {
		ps = append(ps, at(clock[i], v))
	}
	return strings.Join(ps, ",")
}

// metricsWatcher is a watcher with LOOKOUT_SQLDB set against armFake (the LA checks answer nothing),
// whose last round was 5 minutes before metricsNow; round runs one round and returns its line.
func metricsWatcher(t *testing.T, points map[string]string) (round func(now time.Time) string) {
	t.Helper()
	calls := 0
	arm := armFake(t, points, &calls)
	t.Cleanup(arm.Close)
	la := laFake(t, map[string]string{})
	t.Cleanup(la.Close)
	w, _ := fakeWatcher(t, arm.URL, la.URL)
	w.armAPI, w.sqldb = arm.URL, testDB
	w.since = metricsNow.Add(-5 * time.Minute)
	w.judge = func(ctx context.Context, line string) (string, error) { return "quiet", nil }
	return func(now time.Time) string { // the round's line, judged or skipped (quiet)
		t.Helper()
		calls = 0
		got := w.round(context.Background(), now)
		if calls != 1 {
			t.Fatalf("%d metrics requests, want 1", calls)
		}
		return got
	}
}

// metricsRound runs one round with LOOKOUT_SQLDB set against armFake; the LA checks answer nothing.
func metricsRound(t *testing.T, points map[string]string) string {
	t.Helper()
	got := metricsWatcher(t, points)(metricsNow)
	if !strings.Contains(got, "round: 9 checks") {
		t.Errorf("the metrics check is not counted: %s", got)
	}
	return got
}

func TestMetricDBCPU(t *testing.T) {
	got := metricsRound(t, map[string]string{"cpu_percent": closedPoints(`"maximum":91.5,"total":300`, `"maximum":80,"total":200`, `"maximum":79.9`)})
	if !strings.Contains(got, "dbcpu: 2") || strings.Contains(got, "dbworkers") {
		t.Fatal(got)
	}
}

func TestMetricDeadlock(t *testing.T) {
	got := metricsRound(t, map[string]string{"deadlock": closedPoints(`"maximum":0,"total":0`, `"maximum":2,"total":3`, `"maximum":1,"total":1`)})
	if !strings.Contains(got, "deadlock: 4") {
		t.Fatal(got)
	}
}

func TestMetricDBConnFail(t *testing.T) {
	got := metricsRound(t, map[string]string{"connection_failed": closedPoints(`"maximum":5,"total":9`, `"maximum":7,"total":12`, `"maximum":1,"total":1`)})
	if !strings.Contains(got, "dbconnfail: 1") {
		t.Fatal(got)
	}
}

func TestMetricDBWorkers(t *testing.T) {
	got := metricsRound(t, map[string]string{"workers_percent": closedPoints(`"maximum":85,"total":100`, `"maximum":95,"total":100`, ``)})
	if !strings.Contains(got, "dbworkers: 2") || strings.Contains(got, "dbcpu") {
		t.Fatal(got)
	}
}

// Under the lines: no metric key at all.
func TestMetricsQuiet(t *testing.T) {
	got := metricsRound(t, map[string]string{"cpu_percent": closedPoints(`"maximum":12,"total":40`), "deadlock": closedPoints(`"maximum":0,"total":0`),
		"connection_failed": closedPoints(`"maximum":2,"total":9`), "workers_percent": closedPoints(`"maximum":8,"total":26`)})
	if !strings.Contains(got, "· nothing") {
		t.Fatal(got)
	}
}

// The max value goes in the finding's Msg, never in its key; seen moves to the newest closed point.
func TestMetricsMsg(t *testing.T) {
	calls := 0
	arm := armFake(t, map[string]string{"cpu_percent": closedPoints(`"maximum":91.5`, `"maximum":85`)}, &calls)
	defer arm.Close()
	w, _ := fakeWatcher(t, arm.URL, arm.URL)
	w.armAPI, w.sqldb = arm.URL, testDB
	fs, seen, err := w.metrics(context.Background(), metricsNow, nil)
	if err != nil || len(fs) != 1 || fs[0].key != "dbcpu" || fs[0].count != 2 || fs[0].msg != "max 91.5" {
		t.Fatalf("%+v %v", fs, err)
	}
	if want := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC); !seen["dbcpu"].Equal(want) || len(seen) != 1 {
		t.Fatal(seen)
	}
}

// LOOKOUT_SQLDB empty: no metrics request, the round counts only the LA checks.
func TestMetricsSkipped(t *testing.T) {
	calls := 0
	arm := armFake(t, nil, &calls)
	defer arm.Close()
	la := laFake(t, map[string]string{})
	defer la.Close()
	w, _ := fakeWatcher(t, la.URL, la.URL)
	w.armAPI = arm.URL
	w.judge = func(ctx context.Context, line string) (string, error) { return "quiet", nil }
	got := w.round(context.Background(), time.Now())
	if calls != 0 || !strings.Contains(got, "round: 8 checks") {
		t.Fatal(calls, got)
	}
}

// The timespan's from is truncated down to a 5-minute boundary (12:08:30 - 15m = 11:53:30 reads from 11:50),
// so Azure's 5-minute grid cannot shift between rounds.
func TestMetricsFromOnGrid(t *testing.T) {
	var span string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		span = r.URL.Query().Get("timespan")
		w.Write([]byte(`{"value":[]}`))
	}))
	defer srv.Close()
	w, _ := fakeWatcher(t, srv.URL, srv.URL)
	w.armAPI, w.sqldb = srv.URL, testDB
	if _, _, err := w.metrics(context.Background(), metricsNow, nil); err != nil {
		t.Fatal(err)
	}
	if want := "2026-12-11T11:50:00Z/2026-12-11T12:08:30Z"; span != want {
		t.Fatalf("timespan %s, want %s", span, want)
	}
}

// A metrics API that fails is an unsure key, not a stop.
func TestMetricsError(t *testing.T) {
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		w.WriteHeader(403)
	}))
	defer bad.Close()
	la := laFake(t, map[string]string{})
	defer la.Close()
	w, _ := fakeWatcher(t, bad.URL, la.URL)
	w.armAPI, w.sqldb = bad.URL, testDB
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), time.Now())
	if !strings.Contains(got, "unsure dbmetrics: 1") {
		t.Fatal(got)
	}
}

// An open point (its 5 minutes end after now-3m: Azure may still be writing it) is not counted.
func TestMetricsOpenPoint(t *testing.T) {
	got := metricsWatcher(t, map[string]string{"cpu_percent": at("12:00", `"maximum":50`) + "," + at("12:05", `"maximum":95`)})(metricsNow)
	if strings.Contains(got, "dbcpu") || !strings.Contains(got, "· nothing") {
		t.Fatal(got)
	}
}

// A point counted in one round is not counted again in the next, though the next reads it again;
// the point open in round 1 is counted once, in round 2.
func TestMetricsCountedOnce(t *testing.T) {
	round := metricsWatcher(t, map[string]string{"cpu_percent": at("12:00", `"maximum":90`) + "," + at("12:05", `"maximum":95`) + "," + at("12:10", `"maximum":99`)})
	if got := round(metricsNow); !strings.Contains(got, "dbcpu: 1") {
		t.Fatal("round 1:", got)
	}
	if got := round(metricsNow.Add(5 * time.Minute)); !strings.Contains(got, "dbcpu: 1") {
		t.Fatal("round 2:", got)
	}
}

// A point with no value yet (later than 3 minutes) is counted in the round that first reads its value.
func TestMetricsLatePoint(t *testing.T) {
	points := map[string]string{"cpu_percent": at("12:00", "")}
	round := metricsWatcher(t, points)
	if got := round(metricsNow); strings.Contains(got, "dbcpu") {
		t.Fatal("round 1:", got)
	}
	points["cpu_percent"] = at("12:00", `"maximum":88`)
	if got := round(metricsNow.Add(5 * time.Minute)); !strings.Contains(got, "dbcpu: 1") {
		t.Fatal("round 2:", got)
	}
}

// Rounds further apart than 15 minutes (LOOKOUT_EVERY 15m, and a slow round) read back to the last
// point counted, so the points that closed in between are not lost.
func TestMetricsSlowRounds(t *testing.T) {
	round := metricsWatcher(t, map[string]string{"cpu_percent": at("12:00", `"maximum":90`) + "," + at("12:05", `"maximum":95`) + "," +
		at("12:10", `"maximum":96`) + "," + at("12:15", `"maximum":97`)})
	if got := round(metricsNow); !strings.Contains(got, "dbcpu: 1") {
		t.Fatal("round 1:", got)
	}
	if got := round(metricsNow.Add(17 * time.Minute)); !strings.Contains(got, "dbcpu: 3") {
		t.Fatal("round 2:", got)
	}
}

// healthEvents is a Service Health answer: one Active North Europe Container Apps ServiceIssue,
// one Resolved, one West US only.
const healthEvents = `{"value":[
{"name":"NE-1","properties":{"eventType":"ServiceIssue","status":"Active","title":"Container Apps degraded","description":"long text",
 "impact":[{"impactedService":"Container Apps","impactedRegions":[{"impactedRegion":"North Europe","status":"Active"}]}]}},
{"name":"OLD-2","properties":{"eventType":"ServiceIssue","status":"Resolved","title":"SQL Database errors",
 "impact":[{"impactedService":"SQL Database","impactedRegions":[{"impactedRegion":"North Europe","status":"Resolved"}]}]}},
{"name":"WUS-3","properties":{"eventType":"ServiceIssue","status":"Active","title":"Storage errors",
 "impact":[{"impactedService":"Storage","impactedRegions":[{"impactedRegion":"West US","status":"Active"}]}]}}]}`

// healthRound runs one round of a watcher with LOOKOUT_SUBSCRIPTION=s-1 whose ARM answers the
// Service Health events with status and body; the LA checks answer one 5xx row. It returns the
// round's line.
func healthRound(t *testing.T, status int, body string) string {
	t.Helper()
	arm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/msi/token" {
			if r.URL.Query().Get("resource") == armResource {
				w.Write([]byte(`{"access_token":"armtok","expires_on":"9999999999"}`))
				return
			}
			w.Write([]byte(`{"access_token":"tok","expires_on":"9999999999"}`))
			return
		}
		if r.Method != "GET" || r.URL.Path != "/subscriptions/s-1/providers/Microsoft.ResourceHealth/events" ||
			r.URL.Query().Get("api-version") != "2026-07-01" || r.Header.Get("Authorization") != "Bearer armtok" {
			t.Errorf("service health shape: %s %s", r.Method, r.URL)
		}
		w.WriteHeader(status)
		w.Write([]byte(body))
	}))
	t.Cleanup(arm.Close)
	la := laFake(t, map[string]string{"AppRequests": `["GET /x 500",3,""]`})
	t.Cleanup(la.Close)
	w, err := newWatcher(func(k string) string {
		return map[string]string{"LOOKOUT_WORKSPACE": "ws-1", "IDENTITY_ENDPOINT": arm.URL + "/msi/token", "IDENTITY_HEADER": "h",
			"LOOKOUT_SUBSCRIPTION": "s-1"}[k]
	}, &watchLog{path: filepath.Join(t.TempDir(), "watch.log")}, 15*time.Minute, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w.laAPI, w.armAPI = la.URL, arm.URL
	var got string
	w.judge = func(ctx context.Context, line string) (string, error) { got = line; return "quiet", nil }
	w.round(context.Background(), time.Now())
	return got
}

// Only the Active North Europe Container Apps issue is a finding; Resolved and West US are not.
func TestServiceHealth(t *testing.T) {
	got := healthRound(t, 200, healthEvents)
	if n := strings.Count(got, "svchealth:"); n != 1 || !strings.Contains(got, "svchealth:NE-1: 1") ||
		!strings.Contains(got, "round: 9 checks") || !strings.Contains(got, "5xx GET /x 500: 3") {
		t.Fatalf("%d svchealth keys: %s", n, got)
	}
}

// A Service Health read that fails (403) is one svchealth:error key; the other checks still run.
func TestServiceHealthError(t *testing.T) {
	got := healthRound(t, 403, `{"error":{"code":"AuthorizationFailed"}}`)
	if !strings.Contains(got, "svchealth:error: 1") || strings.Count(got, "svchealth:") != 1 || !strings.Contains(got, "5xx GET /x 500: 3") {
		t.Fatal(got)
	}
}
