package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/havluma/carrier/msg"
)

// The metrics check reads one Azure SQL database's platform metrics (Azure Monitor, through
// management.azure.com with the managed identity's token; Monitoring Reader on the database is
// enough). Only numbers come back, so nothing of a customer's can be in it.

// armResource is the token audience of Azure Resource Manager (Azure Monitor metrics).
const armResource = "https://management.azure.com/"

// metric is one Azure SQL DB metric and its line: a 5-minute point is over the line when its
// value (Maximum or Total) is at or above it. sum: the count is the points' total, not how many
// points are over the line. dtu_consumption_percent is not asked for: a vCore database (as in
// an elastic pool on vCores) has no such metric, and asking for it fails the whole request.
type metric struct {
	key, name, agg string
	line           float64
	sum            bool
}

var dbMetrics = []metric{
	{"dbcpu", "cpu_percent", "maximum", 80, false},
	{"deadlock", "deadlock", "total", 1, true},
	{"dbconnfail", "connection_failed", "total", 10, false},
	{"dbworkers", "workers_percent", "maximum", 80, false},
}

// Azure Monitor writes a 5-minute point 1-3 minutes late, so a round's own window would read the
// last point partial or not at all, and never again. A round therefore reads the last 15 minutes
// (further back to the oldest point already counted, when rounds are further apart; at most
// metricsBack) and counts only closed points (timeStamp+5m <= now-metricsLate) newer than the
// last point counted for that metric (seen). The first round (no seen) counts every closed point.
const (
	metricsSpan = 15 * time.Minute
	metricsLate = 3 * time.Minute
	metricsBack = time.Hour
	metricsStep = 5 * time.Minute
)

// metrics reads the database's recent 5-minute points and returns a finding for each metric with
// a new closed point over its line, and seen moved forward to the newest closed point read (the
// caller keeps it for the next round).
func (w *watcher) metrics(ctx context.Context, now time.Time, seen map[string]time.Time) ([]finding, map[string]time.Time, error) {
	from := now.Add(-metricsSpan)
	for _, m := range dbMetrics {
		if s, ok := seen[m.key]; ok && s.Before(from) {
			from = s
		}
	}
	if from.Before(now.Add(-metricsBack)) {
		from = now.Add(-metricsBack)
	}
	// on Azure's 5-minute grid, so the grid cannot shift between rounds
	from = from.Truncate(metricsStep)
	closed := now.Add(-metricsLate - metricsStep) // a point is closed when its timeStamp is at or before this
	tok, err := w.id.token(ctx, armResource)
	if err != nil {
		return nil, nil, err
	}
	names := ""
	for i, m := range dbMetrics {
		if i > 0 {
			names += ","
		}
		names += m.name
	}
	q := url.Values{
		"api-version": {"2023-10-01"},
		"metricnames": {names},
		"timespan":    {from.UTC().Format(time.RFC3339) + "/" + now.UTC().Format(time.RFC3339)},
		"interval":    {"PT5M"},
		"aggregation": {"Maximum,Total"},
	}
	req, err := http.NewRequestWithContext(ctx, "GET", w.armAPI+w.sqldb+"/providers/Microsoft.Insights/metrics?"+q.Encode(), nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := w.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, nil, fmt.Errorf("metrics: %s", resp.Status)
	}
	var out struct {
		Value []struct {
			Name struct {
				Value string `json:"value"`
			} `json:"name"`
			Timeseries []struct {
				Data []struct {
					TimeStamp string   `json:"timeStamp"`
					Maximum   *float64 `json:"maximum"`
					Total     *float64 `json:"total"`
				} `json:"data"`
			} `json:"timeseries"`
		} `json:"value"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, nil, fmt.Errorf("metrics: unreadable answer")
	}
	var fs []finding
	next := map[string]time.Time{}
	for k, s := range seen {
		next[k] = s
	}
	for _, m := range dbMetrics {
		last := seen[m.key]
		n, max, valued := 0, 0.0, false
		for _, v := range out.Value {
			if v.Name.Value != m.name {
				continue
			}
			for _, ts := range v.Timeseries {
				for _, p := range ts.Data {
					x := p.Maximum
					if m.agg == "total" {
						x = p.Total
					}
					if x == nil {
						continue // no value (yet): a late point is read in a later round
					}
					at, err := time.Parse(time.RFC3339, p.TimeStamp)
					if err != nil || at.After(closed) || !at.After(last) {
						continue // open, or counted already
					}
					if at.After(next[m.key]) {
						next[m.key] = at
					}
					if !valued || *x > max {
						max, valued = *x, true
					}
					if *x >= m.line {
						if m.sum {
							n += int(*x)
						} else {
							n++
						}
					}
				}
			}
		}
		if n > 0 {
			fs = append(fs, finding{key: m.key, count: n, msg: "max " + strconv.FormatFloat(max, 'f', -1, 64), kind: msg.Ripple})
		}
	}
	return fs, next, nil
}
