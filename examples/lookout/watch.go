package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/vessel/open"
)

// The watcher looks at one production system, read-only: its Log Analytics workspace (through
// the query API, with the container's managed identity) and a few URLs that must answer. It is
// the eyes only: each round it writes ONE raw line to the watch log, every key with its count,
// and hands that line to the vessel (judge), which decides with its purpose what it means. Only
// keys (operation names, exception types, status codes) and counts are written: never message
// text, request bodies or anything a customer typed (see clean).

// laResource is the token audience of the Log Analytics query API.
const laResource = "https://api.loganalytics.io"

// identity gets tokens from the managed identity endpoint of Azure Container Apps
// (IDENTITY_ENDPOINT, IDENTITY_HEADER; clientID picks a user-assigned identity).
type identity struct {
	endpoint, header, clientID string
	client                     *http.Client

	mu    sync.Mutex
	cache map[string]cachedToken
}

type cachedToken struct {
	token string
	until time.Time
}

func (id *identity) token(ctx context.Context, resource string) (string, error) {
	id.mu.Lock()
	defer id.mu.Unlock()
	if c, ok := id.cache[resource]; ok && time.Now().Before(c.until) {
		return c.token, nil
	}
	if id.endpoint == "" || id.header == "" {
		return "", errors.New("no managed identity (IDENTITY_ENDPOINT/IDENTITY_HEADER not set)")
	}
	q := url.Values{"resource": {resource}, "api-version": {"2019-08-01"}}
	if id.clientID != "" {
		q.Set("client_id", id.clientID)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", id.endpoint+"?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-IDENTITY-HEADER", id.header)
	resp, err := id.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("identity: %s", resp.Status)
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresOn   string `json:"expires_on"` // unix seconds, as a string
	}
	if err := json.NewDecoder(resp.Body).Decode(&t); err != nil || t.AccessToken == "" {
		return "", fmt.Errorf("identity: no token in the answer")
	}
	until := time.Now().Add(5 * time.Minute)
	if s, err := strconv.ParseInt(t.ExpiresOn, 10, 64); err == nil {
		until = time.Unix(s, 0).Add(-5 * time.Minute)
	}
	if id.cache == nil {
		id.cache = map[string]cachedToken{}
	}
	id.cache[resource] = cachedToken{t.AccessToken, until}
	return t.AccessToken, nil
}

// check is one KQL query. Every query yields the columns Name (the key), N (a count) and Msg
// (one sample text, may be empty); what it returns is cleaned before it is written anywhere.
// span is how far back it looks: zero is since the last round; a check with a span looks over
// more than one round, so each of its keys goes in a round at most once per spanEvery.
type check struct {
	name, kql string
	span      time.Duration
}

// spanEvery is how often a key of a check with a span may come again while it stays true.
const spanEvery = 24 * time.Hour

// checks are written for the tables of an App Insights (workspace-based) component and of
// Container Apps. The system log's columns are not known for sure, hence column_ifexists.
var checks = []check{
	{name: "5xx", kql: `AppRequests
| where toint(ResultCode) >= 500
| summarize N = count() by Name = strcat(Name, " ", ResultCode)
| extend Msg = ""`},
	{name: "exception", kql: `AppExceptions
| summarize N = count(), Msg = take_any(OuterMessage) by Name = iff(isempty(ProblemId), ExceptionType, ProblemId)`},
	{name: "dependency", kql: `AppDependencies
| where Success == false
| summarize N = count() by Name = strcat(Target, " ", ResultCode)
| extend Msg = ""`},
	{name: "system", kql: `ContainerAppSystemLogs_CL
| extend R = tostring(column_ifexists("Reason_s", "")), L = tostring(column_ifexists("Log_s", "")), A = tostring(column_ifexists("ContainerAppName_s", ""))
| where strcat(R, " ", L) matches regex @"(?i)(restart|crash|oom|probe.{0,12}fail|back-?off)"
| summarize N = count() by Name = strcat(A, " ", R)
| extend Msg = ""`},
	// A Container App job that fails every run and never completes: over 48 h, as a weekly or
	// daily job runs too seldom for one round. Jobs with only SuccessfulCreate/Delete rows stay quiet.
	{name: "jobfail", span: 48 * time.Hour, kql: `ContainerAppSystemLogs_CL
| extend J = tostring(column_ifexists("JobName_s", "")), R = tostring(column_ifexists("Reason_s", ""))
| where isnotempty(J)
| summarize Started = countif(R == "ContainerStarted"), Done = countif(R == "Completed"), Dead = countif(R in ("DeadlineExceeded", "BackoffLimitExceeded")) by J
| where Dead > 0 and Done == 0
| project Name = J, N = Dead, Msg = strcat("started ", tostring(Started), ", completed 0, failed ", tostring(Dead), " in 48h")`},
	// The p95 goes in Msg, not in Name: the key (check+Name) must stay the same from round to round.
	// SignalR hub requests last as long as the connection, so their duration is not slowness.
	{name: "slow", kql: `AppRequests
| where Name !contains "/hubs/"
| summarize N = count(), P95 = percentile(DurationMs, 95) by Name
| where N >= 5 and P95 >= 3000
| project Name, N, Msg = strcat("p95 ", tostring(toint(P95)), "ms")`},
	{name: "slowdep", kql: `AppDependencies
| summarize N = count(), P95 = percentile(DurationMs, 95) by Name = strcat(Type, " ", Target)
| where N >= 5 and P95 >= 5000
| project Name, N, Msg = strcat("p95 ", tostring(toint(P95)), "ms")`},
	// a burst of 4xx, not single 404s; 401 is auth noise
	{name: "4xx", kql: `AppRequests
| where toint(ResultCode) between (400 .. 499) and toint(ResultCode) != 401
| summarize N = count() by Name = strcat(Name, " ", ResultCode)
| where N >= 50
| extend Msg = ""`},
}

type watcher struct {
	laAPI     string // https://api.loganalytics.io
	workspace string
	armAPI    string // https://management.azure.com, for the database metrics
	sqldb     string // the Azure SQL database's resource id (LOOKOUT_SQLDB); empty: no metrics check
	sqlDSN    string // LOOKOUT_SQL as a go-mssqldb connection string; empty: no Query Store check
	sub       string // the subscription whose Service Health is read (see svcHealth); empty: no such check
	urls      []string
	id        *identity
	client    *http.Client // for the queries
	up        *http.Client // for the URL checks: 5 s, redirects not followed
	log       *watchLog
	issues    *issuer     // nil: no issues are filed; else a key held fileAfter rounds is filed (see fileHeld)
	judge     open.Runner // the vessel: gets each round's line; nil: the line is only written

	since time.Time
	// metricSeen: per metric key, the timeStamp of the newest closed 5-minute point counted (see
	// metrics); empty until the first round that read the metrics.
	metricSeen map[string]time.Time
	// qsSeen: per Query Store key and query_id, the interval last reported (see qsPick).
	qsSeen map[string]time.Time
	// spanSeen: per key of a check with a span, the round it was last put in (see spanEvery).
	spanSeen map[string]time.Time
	// held: per key, how many consecutive rounds it was in (see fileHeld); a key missing from a
	// round is dropped. Kept in this process only.
	held map[string]int
	// judged: the keys and counts of the last round the vessel judged (see quiet); nil before
	// the first.
	judged map[string]int
}

// fileAfter is how many consecutive rounds a key must be in before its issue is filed, and
// filePerRound how many keys at most are filed in one round (the longest held first), so a
// first round after a deploy cannot flood GitHub.
const (
	fileAfter    = 2
	filePerRound = 5
)

// judgeTime is how long the vessel may take over one round.
const judgeTime = 5 * time.Minute

// finding is one thing a round saw: key is check+name, count how many.
type finding struct {
	key   string
	count int
	msg   string
	kind  msg.Kind
}

// query runs one KQL query over [from, to) and returns its rows as findings.
func (w *watcher) query(ctx context.Context, c check, from, to time.Time) ([]finding, error) {
	tok, err := w.id.token(ctx, laResource)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]string{
		"query":    c.kql,
		"timespan": from.UTC().Format(time.RFC3339) + "/" + to.UTC().Format(time.RFC3339),
	})
	req, err := http.NewRequestWithContext(ctx, "POST", w.laAPI+"/v1/workspaces/"+url.PathEscape(w.workspace)+"/query", strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096)) // its text may quote the data: not kept
		return nil, fmt.Errorf("query: %s", resp.Status)
	}
	var out struct {
		Tables []struct {
			Columns []struct {
				Name string `json:"name"`
			} `json:"columns"`
			Rows [][]any `json:"rows"`
		} `json:"tables"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("query: unreadable answer")
	}
	var fs []finding
	for _, t := range out.Tables {
		col := map[string]int{}
		for i, c := range t.Columns {
			col[c.Name] = i
		}
		at := func(row []any, name string) any {
			if i, ok := col[name]; ok && i < len(row) {
				return row[i]
			}
			return nil
		}
		for _, row := range t.Rows {
			n := 0
			switch v := at(row, "N").(type) {
			case float64:
				n = int(v)
			case string:
				n, _ = strconv.Atoi(v)
			}
			name, _ := at(row, "Name").(string)
			m, _ := at(row, "Msg").(string)
			fs = append(fs, finding{key: c.name + " " + clean(strings.TrimSpace(name)), count: n, msg: clean(m), kind: msg.Ripple})
		}
	}
	return fs, nil
}

// probe GETs one URL: down when it does not answer 2xx/3xx within the up client's 5 s.
func (w *watcher) probe(ctx context.Context, u string) (finding, bool) {
	key := "down " + u // the host's own configuration, not data from the system
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return finding{key: key, count: 1, msg: "bad URL", kind: msg.Ripple}, true
	}
	resp, err := w.up.Do(req)
	if err != nil {
		why := "no answer"
		var ne interface{ Timeout() bool }
		if errors.As(err, &ne) && ne.Timeout() {
			why = "no answer within 5 s"
		}
		return finding{key: key, count: 1, msg: why, kind: msg.Ripple}, true
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return finding{key: key, count: 1, msg: resp.Status, kind: msg.Ripple}, true
	}
	return finding{}, false
}

// round looks once: every query since the last round (or over its span), every URL; then
// writes one raw line (keys and counts) and hands it to the vessel, then files the keys held
// long enough (fileHeld). A failing vessel or filer is an unsure line, no more.
func (w *watcher) round(ctx context.Context, now time.Time) string {
	cur := map[string]finding{}
	add := func(f finding) {
		if old, ok := cur[f.key]; ok {
			f.count += old.count
		}
		cur[f.key] = f
	}
	spanNext := map[string]time.Time{}
	spanKept := map[string]bool{} // true for its check, kept out of this round by spanEvery
	for k, at := range w.spanSeen {
		if at.After(now.Add(-spanEvery)) {
			spanNext[k] = at
		}
	}
	for _, c := range checks {
		from := w.since
		if c.span > 0 {
			from = now.Add(-c.span)
		}
		fs, err := w.query(ctx, c, from, now)
		if err != nil {
			log.Printf("watch %s: %v", c.name, err)
			add(finding{key: "unsure " + c.name, count: 1, msg: "could not query: " + clean(err.Error()), kind: msg.Unsure})
			continue
		}
		for _, f := range fs {
			if f.count <= 0 {
				continue
			}
			if c.span > 0 {
				if _, ok := spanNext[f.key]; ok {
					spanKept[f.key] = true
					continue // put in a round less than spanEvery ago
				}
				spanNext[f.key] = now
			}
			add(f)
		}
	}
	nChecks := len(checks)
	var seen map[string]time.Time
	if w.sqldb != "" {
		nChecks++
		fs, next, err := w.metrics(ctx, now, w.metricSeen)
		seen = next
		if err != nil {
			log.Printf("watch dbmetrics: %v", err)
			add(finding{key: "unsure dbmetrics", count: 1, msg: "could not read the metrics: " + clean(err.Error()), kind: msg.Unsure})
		}
		for _, f := range fs {
			add(f)
		}
	}
	var qsNext map[string]time.Time
	if w.sqlDSN != "" {
		nChecks++
		fs, next, err := w.querystore(ctx, now)
		qsNext = next
		if err != nil {
			log.Printf("watch querystore: %v", err)
			add(finding{key: "unsure querystore", count: 1, msg: "could not read the Query Store: " + clean(err.Error()), kind: msg.Unsure})
		}
		for _, f := range fs {
			add(f)
		}
	}
	if w.sub != "" {
		nChecks++
		for _, f := range w.svcHealth(ctx) {
			add(f)
		}
	}
	for _, u := range w.urls {
		if f, down := w.probe(ctx, u); down {
			add(f)
		}
	}
	if ctx.Err() != nil {
		return "" // stopped mid-round: nothing to say about it
	}
	w.since = now
	if seen != nil {
		w.metricSeen = seen
	}
	if qsNext != nil {
		w.qsSeen = qsNext
	}
	w.spanSeen = spanNext
	m := msg.Message{Kind: msg.Tell, From: name, About: "prod", Text: rawRound(cur, nChecks, len(w.urls))}
	skip := w.judge != nil && quiet(cur, w.judged)
	if skip {
		m.Text += skipped
	}
	if w.judge != nil && quiet(cur, nil) {
		w.judged = map[string]int{} // a clean round: a key that comes back is new again
	}
	line := msg.FormatVoice(now, m)
	w.log.add(now, m)
	if w.judge != nil && !skip {
		jctx, cancel := context.WithTimeout(ctx, judgeTime)
		_, err := w.judge(jctx, "(round from watcher · prod) "+line)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Printf("judge: %v", err)
			w.log.add(now, msg.Message{Kind: msg.Unsure, From: name, About: "prod", Text: "could not judge the round: " + clean(err.Error())})
		} else if err == nil {
			w.judged = counts(cur)
		}
	}
	w.fileHeld(ctx, cur, spanKept, now)
	return line
}

// skipped marks a round line the vessel was not asked about (see quiet).
const skipped = " · skipped (quiet)"

// quiet is true when a round brings nothing new, so the vessel (a model call) is skipped: no key
// with a count above 0, or exactly the keys of the last judged round with no count higher.
func quiet(cur map[string]finding, judged map[string]int) bool {
	some := false
	for _, f := range cur {
		some = some || f.count > 0
	}
	if !some {
		return true
	}
	if judged == nil || len(cur) != len(judged) {
		return false
	}
	for k, f := range cur {
		if n, ok := judged[k]; !ok || f.count > n {
			return false
		}
	}
	return true
}

// counts is each key of a round with its count.
func counts(cur map[string]finding) map[string]int {
	out := make(map[string]int, len(cur))
	for k, f := range cur {
		out[k] = f.count
	}
	return out
}

// fileKinds are the checks whose keys may go to GitHub. 4xx and slow keys carry request names
// (raw paths can hold names): they, and the rest, stay in the outbox only.
var fileKinds = map[string]bool{"5xx": true, "exception": true, "dependency": true, "system": true, "jobfail": true, "down": true}

// fileHeld counts, per key, the consecutive rounds it was in, and files the keys held
// fileAfter rounds or more, of fileKinds only: at most filePerRound, the keys with no open
// issue first, then the longest held (ties: by key). A key
// of a check with a span counts a round only when it was put in it; while spanEvery keeps it out
// (its check still finds it) its count stays as it is. A key missing otherwise starts again
// from 0. Unsure keys (a check that could not run) are not findings: never counted or filed.
// A filing error is an unsure line in the watch log; the round goes on.
func (w *watcher) fileHeld(ctx context.Context, cur map[string]finding, spanKept map[string]bool, now time.Time) {
	if w.issues == nil {
		return
	}
	next := map[string]int{}
	for k, f := range cur {
		if f.kind != msg.Unsure {
			next[k] = w.held[k] + 1
		}
	}
	for k := range spanKept {
		if _, ok := next[k]; !ok && w.held[k] > 0 {
			next[k] = w.held[k]
		}
	}
	w.held = next
	var due []string
	known := map[string]bool{}
	for k, n := range next {
		if _, in := cur[k]; in && n >= fileAfter && fileKinds[strings.SplitN(k, " ", 2)[0]] {
			due = append(due, k)
			known[k] = w.issues.known(k)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if known[due[i]] != known[due[j]] { // no open issue yet first: filed keys cannot starve a new one
			return !known[due[i]]
		}
		if next[due[i]] != next[due[j]] {
			return next[due[i]] > next[due[j]]
		}
		return due[i] < due[j]
	})
	if len(due) > filePerRound {
		due = due[:filePerRound]
	}
	for _, k := range due {
		if ctx.Err() != nil {
			return
		}
		if err := w.issues.file(ctx, cur[k], now); err != nil {
			log.Printf("issue: %v", err)
			w.log.add(now, msg.Message{Kind: msg.Unsure, From: name, About: "prod", Text: "could not file an issue: " + clean(err.Error())})
		}
	}
}

// rawRound is a round's text: every key with its count, sorted; no message text.
func rawRound(cur map[string]finding, nChecks, nURLs int) string {
	keys := make([]string, 0, len(cur))
	for k := range cur {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s: %d", k, cur[k].count)
	}
	text := fmt.Sprintf("round: %d checks, %d URLs · ", nChecks, nURLs)
	if len(parts) == 0 {
		return text + "nothing"
	}
	return text + strings.Join(parts, " | ")
}

var (
	// a name with an address: `Anna Svensson <a@b.se>`, `"Svensson, Anna" a@b.se`, `a@b.se (Anna S)`
	reNameEmail = regexp.MustCompile(`(?:"[^"]{0,60}"|'[^']{0,60}'|(?:\p{Lu}[\p{L}'.\-]*,?\s+){1,4})[<(\[]?\s*[^\s@<>()\[\]"']+@[^\s@<>()\[\]"']+\s*[>)\]]?`)
	reEmailName = regexp.MustCompile(`[^\s@<>()\[\]"']+@[^\s@<>()\[\]"']+\s*[(<\["]\s*[^)>\]"]{0,60}[)>\]"]`)
	reEmail     = regexp.MustCompile(`[^\s@]+@[^\s@]+`)
	reGUID      = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	// digit groups with spaces, dashes or dots between: phone, card, personal and account numbers
	reSpaced = regexp.MustCompile(`[0-9]{1,4}(?:[ .\-]+[0-9]{1,4}){2,}`)
	reDigits = regexp.MustCompile(`[0-9]{4,}`)
	reSpace  = regexp.MustCompile(`\s+`)
)

// clean makes a text from the system fit for the log: e-mail addresses (with a name beside
// them) and GUIDs go, three or more digit groups split by spaces, dashes or dots and runs of
// four or more digits become #, whitespace one space, at most 80 characters. It is for the
// local log only: names in free text survive it, so message text never goes to GitHub.
func clean(s string) string {
	s = reNameEmail.ReplaceAllString(s, "<email>")
	s = reEmailName.ReplaceAllString(s, "<email>")
	s = reEmail.ReplaceAllString(s, "<email>")
	s = reGUID.ReplaceAllString(s, "#")
	s = reSpaced.ReplaceAllString(s, "#")
	s = reDigits.ReplaceAllString(s, "#")
	s = strings.TrimSpace(reSpace.ReplaceAllString(s, " "))
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

func (w *watcher) run(ctx context.Context, every time.Duration) {
	for {
		w.round(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}
