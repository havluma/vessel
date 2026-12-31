package main

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// qsNow is the tests' round time; qsHour the Query Store interval it is in.
var (
	qsNow  = time.Date(2026, 12, 11, 12, 10, 0, 0, time.UTC)
	qsHour = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
)

// keys is the findings as "key count" lines, in their order.
func keys(fs []finding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.key+" "+strconv.Itoa(f.count))
	}
	return strings.Join(out, ",")
}

// qsslow: a last-hour weighted average of 2000 ms or more, with 5 or more executions.
func TestQSSlow(t *testing.T) {
	fs, _ := qsPick([]qsRow{
		{id: 1, at: qsHour, ms: 2000, n: 5},
		{id: 2, at: qsHour, ms: 1999.9, n: 100},
		{id: 3, at: qsHour, ms: 9000, n: 4},
		{id: 4, at: qsHour, ms: 3000, n: 7},
	}, nil, qsNow)
	if got := keys(fs); got != "qsslow 4 7,qsslow 1 5" {
		t.Fatal(got)
	}
	if fs[0].msg != "avg 3000 ms" {
		t.Fatal(fs[0].msg)
	}
}

// qsregress: last hour 3x or more of the prior 7 days and 500 ms or more, 5+ executions now and
// 20+ before.
func TestQSRegress(t *testing.T) {
	fs, _ := qsPick([]qsRow{
		{id: 1, at: qsHour, ms: 1500, n: 5, priorMs: 500, priorN: 20},
		{id: 2, at: qsHour, ms: 1499, n: 50, priorMs: 500, priorN: 500},
		{id: 3, at: qsHour, ms: 1800, n: 50, priorMs: 100, priorN: 19},
		{id: 4, at: qsHour, ms: 1800, n: 4, priorMs: 100, priorN: 500},
		{id: 5, at: qsHour, ms: 800, n: 6, priorMs: 0, priorN: 0},
	}, nil, qsNow)
	if got := keys(fs); got != "qsregress 1 5" || fs[0].msg != "avg 1500 ms, 3.0x of 500 ms" {
		t.Fatal(keys(fs), fs)
	}
}

// qsregress needs a last-hour average of 500 ms or more: 2 -> 18 ms (9x) is not news, 100 -> 500 is.
func TestQSRegressMinMs(t *testing.T) {
	fs, _ := qsPick([]qsRow{
		{id: 1, at: qsHour, ms: 18, n: 500, priorMs: 2, priorN: 5000},
		{id: 2, at: qsHour, ms: 499, n: 50, priorMs: 100, priorN: 500},
		{id: 3, at: qsHour, ms: 500, n: 50, priorMs: 100, priorN: 500},
	}, nil, qsNow)
	if got := keys(fs); got != "qsregress 3 50" {
		t.Fatal("want only qsregress 3 50, got:", got)
	}
}

// The HAVING minimum is qsMinN, passed as @minN, not a literal.
func TestQSQueryMinN(t *testing.T) {
	if !strings.HasSuffix(qsQuery, "THEN rs.count_executions ELSE 0 END) >= @minN") {
		t.Fatal("qsQuery's HAVING does not use @minN (qsMinN):", qsQuery[strings.LastIndex(qsQuery, "HAVING"):])
	}
}

// qsabort: aborted or failed runs (execution_type 3, 4) in the last closed hour, one is enough;
// count = those runs, the max duration in the sample; abort rows feed no other key and other rows
// no qsabort; at most 5, the longest first; once per interval.
func TestQSAbort(t *testing.T) {
	if !strings.Contains(qsAbortQuery, "execution_type IN (3, 4)") || strings.Contains(qsAbortQuery, "query_sql_text") {
		t.Fatal("qsAbortQuery:", qsAbortQuery)
	}
	rows := []qsRow{
		{id: 7748940, at: qsHour, ms: 119800, n: 1, abort: true},
		{id: 2, at: qsHour, ms: 9000, n: 0, abort: true},
		{id: 3, at: qsHour, ms: 3000, n: 9, priorMs: 100, priorN: 500, abort: true},
		{id: 4, at: qsHour, ms: 3000, n: 9},
	}
	for i := int64(10); i <= 14; i++ {
		rows = append(rows, qsRow{id: i, at: qsHour, ms: float64(100 * i), n: 1, abort: true})
	}
	fs, seen := qsPick(rows, nil, qsNow)
	if got := keys(fs); got != "qsslow 4 9,qsabort 7748940 1,qsabort 3 9,qsabort 14 1,qsabort 13 1,qsabort 12 1" {
		t.Fatal(got)
	}
	if fs[1].msg != "aborted or failed, max 119800 ms" {
		t.Fatal(fs[1].msg)
	}
	if fs, _ = qsPick(rows[:1], seen, qsNow.Add(15*time.Minute)); len(fs) != 0 {
		t.Fatal("same interval again:", keys(fs))
	}
	rows[0].at = qsHour.Add(time.Hour)
	if fs, _ = qsPick(rows[:1], seen, qsNow.Add(time.Hour)); keys(fs) != "qsabort 7748940 1" {
		t.Fatal("next interval:", keys(fs))
	}
}

// A query_id is reported once per Query Store interval: the 15-minute rounds within the same hour
// do not repeat it; the next interval reports it again.
func TestQSOncePerInterval(t *testing.T) {
	slow := []qsRow{{id: 7, at: qsHour, ms: 2500, n: 9, priorMs: 500, priorN: 40}}
	fs, seen := qsPick(slow, nil, qsNow)
	if got := keys(fs); got != "qsslow 7 9,qsregress 7 9" {
		t.Fatal("round 1:", got)
	}
	slow[0].n = 12
	fs, seen = qsPick(slow, seen, qsNow.Add(15*time.Minute))
	if len(fs) != 0 {
		t.Fatal("round 2:", keys(fs))
	}
	slow[0].at = qsHour.Add(time.Hour)
	fs, _ = qsPick(slow, seen, qsNow.Add(time.Hour))
	if got := keys(fs); got != "qsslow 7 12,qsregress 7 12" {
		t.Fatal("next interval:", got)
	}
}

// At most 5 queries per key, the worst first.
func TestQSTop5(t *testing.T) {
	var rows []qsRow
	for i := int64(1); i <= 7; i++ {
		rows = append(rows, qsRow{id: i, at: qsHour, ms: float64(2000 + 100*i), n: 5})
	}
	fs, seen := qsPick(rows, nil, qsNow)
	if got := keys(fs); got != "qsslow 7 5,qsslow 6 5,qsslow 5 5,qsslow 4 5,qsslow 3 5" || len(seen) != 5 {
		t.Fatal(got, seen)
	}
}

// LOOKOUT_SQL is server/database; the app's fedauth is the managed identity, LOOKOUT_SQL_AUTH overrides it.
func TestQSDSN(t *testing.T) {
	w, _ := fakeWatcher(t, "http://id", "http://la")
	if w.sqlDSN != "" {
		t.Fatal("no LOOKOUT_SQL, still a DSN:", w.sqlDSN)
	}
	if d, err := qsDSN("srv.database.windows.net/db1", "", ""); err != nil || !strings.Contains(d, "server=srv.database.windows.net;database=db1;fedauth=ActiveDirectoryManagedIdentity;") {
		t.Fatal(d, err)
	}
	if d, _ := qsDSN("srv/db1", "", "cid"); !strings.HasSuffix(d, ";user id=cid") {
		t.Fatal(d)
	}
	if d, _ := qsDSN("srv/db1", "ActiveDirectoryDefault", "cid"); !strings.Contains(d, "fedauth=ActiveDirectoryDefault;") || strings.Contains(d, "user id") {
		t.Fatal(d)
	}
	if _, err := qsDSN("srv", "", ""); err == nil {
		t.Fatal("no database, no error")
	}
}
