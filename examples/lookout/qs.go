package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/havluma/carrier/msg"
	"github.com/microsoft/go-mssqldb/azuread"
)

// The Query Store check reads one Azure SQL database's Query Store (LOOKOUT_SQL, server/database)
// with the managed identity (a database user with VIEW DATABASE STATE), read-only, on a connection
// of its own each round. Only query_id and numbers are read: never the query text, which may hold
// a customer's literals.

const (
	qsTimeout      = 30 * time.Second
	qsSlowMs       = 2000 // qsslow: a last-hour weighted average at or above this (ms)
	qsMinN         = 5    // last-hour executions at least this (qsslow and qsregress)
	qsRegressX     = 3    // qsregress: the last-hour average at least this times the prior 7 days' one
	qsRegressMinMs = 500  // qsregress: and the last-hour average at least this (ms): 2 -> 18 ms is not news
	qsPriorN       = 20   // qsregress: prior executions at least this
	qsTop          = 5    // at most this many queries per key and round
	qsKeep         = 2 * time.Hour
)

// qsQuery is, per query run qsMinN+ times (@minN) in the last hour (the Query Store intervals
// that started within it), its newest interval and weighted average (ms) and executions, in the
// last hour and in the 7 days before it.
const qsQuery = `DECLARE @hour datetime2 = DATEADD(hour, -1, SYSUTCDATETIME());
SELECT q.query_id,
	MAX(CASE WHEN i.start_time > @hour THEN i.start_time END),
	ISNULL(SUM(CASE WHEN i.start_time > @hour THEN rs.avg_duration * rs.count_executions END) / NULLIF(SUM(CASE WHEN i.start_time > @hour THEN rs.count_executions END), 0) / 1000, 0),
	SUM(CASE WHEN i.start_time > @hour THEN rs.count_executions ELSE 0 END),
	ISNULL(SUM(CASE WHEN i.start_time <= @hour THEN rs.avg_duration * rs.count_executions END) / NULLIF(SUM(CASE WHEN i.start_time <= @hour THEN rs.count_executions END), 0) / 1000, 0),
	SUM(CASE WHEN i.start_time <= @hour THEN rs.count_executions ELSE 0 END)
FROM sys.query_store_runtime_stats rs
JOIN sys.query_store_runtime_stats_interval i ON i.runtime_stats_interval_id = rs.runtime_stats_interval_id
JOIN sys.query_store_plan p ON p.plan_id = rs.plan_id
JOIN sys.query_store_query q ON q.query_id = p.query_id
WHERE i.start_time > DATEADD(day, -7, @hour)
GROUP BY q.query_id
HAVING SUM(CASE WHEN i.start_time > @hour THEN rs.count_executions ELSE 0 END) >= @minN`

// qsAbortQuery is, per query with aborted (execution_type 3) or failed (4, exception) runs in the
// last closed hour (the Query Store intervals that ended within the hour before now), its newest
// such interval, those runs and their longest duration (ms). No minimum: one is news.
const qsAbortQuery = `DECLARE @now datetime2 = SYSUTCDATETIME();
SELECT p.query_id,
	MAX(i.start_time),
	CAST(MAX(rs.max_duration) AS float) / 1000,
	SUM(rs.count_executions)
FROM sys.query_store_runtime_stats rs
JOIN sys.query_store_runtime_stats_interval i ON i.runtime_stats_interval_id = rs.runtime_stats_interval_id
JOIN sys.query_store_plan p ON p.plan_id = rs.plan_id
WHERE rs.execution_type IN (3, 4) AND i.end_time <= @now AND i.end_time > DATEADD(hour, -1, @now)
GROUP BY p.query_id
HAVING SUM(rs.count_executions) >= 1`

// qsRow is one query's numbers: the last hour (ms, n; at: start of its newest Query Store
// interval) and the 7 days before (priorMs, priorN). An abort row (qsAbortQuery, abort set) has
// the aborted/failed runs in n, their longest duration in ms and their newest interval in at.
type qsRow struct {
	id          int64
	at          time.Time
	ms, priorMs float64
	n, priorN   int64
	abort       bool
}

// qsDSN makes a go-mssqldb connection string from LOOKOUT_SQL (server/database) and the fedauth
// (ActiveDirectoryManagedIdentity, or LOOKOUT_SQL_AUTH); clientID picks a user-assigned identity.
func qsDSN(target, auth, clientID string) (string, error) {
	host, db, ok := strings.Cut(strings.TrimSpace(target), "/")
	if !ok || host == "" || db == "" || strings.ContainsAny(target, ";=") {
		return "", errors.New("LOOKOUT_SQL is not <server>/<database>")
	}
	if auth == "" {
		auth = azuread.ActiveDirectoryManagedIdentity
	}
	dsn := "server=" + host + ";database=" + db + ";fedauth=" + auth + ";encrypt=true;app name=lookout"
	if clientID != "" && auth == azuread.ActiveDirectoryManagedIdentity {
		dsn += ";user id=" + clientID
	}
	return dsn, nil
}

// querystore reads the Query Store once and returns the findings and seen moved forward (the
// caller keeps it for the next round).
func (w *watcher) querystore(ctx context.Context, now time.Time) ([]finding, map[string]time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, qsTimeout)
	defer cancel()
	db, err := sql.Open(azuread.DriverName, w.sqlDSN)
	if err != nil {
		return nil, nil, err
	}
	defer db.Close()
	rs, err := qsRead(ctx, db, qsQuery, func(r *qsRow) []any {
		return []any{&r.id, &r.at, &r.ms, &r.n, &r.priorMs, &r.priorN}
	}, sql.Named("minN", qsMinN))
	if err != nil {
		return nil, nil, err
	}
	aborts, err := qsRead(ctx, db, qsAbortQuery, func(r *qsRow) []any {
		r.abort = true
		return []any{&r.id, &r.at, &r.ms, &r.n}
	})
	if err != nil {
		return nil, nil, err
	}
	fs, next := qsPick(append(rs, aborts...), w.qsSeen, now)
	return fs, next, nil
}

// qsRead runs one query and scans each row into a qsRow (cols: the fields, in column order).
func qsRead(ctx context.Context, db *sql.DB, query string, cols func(*qsRow) []any, args ...any) ([]qsRow, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rs []qsRow
	for rows.Next() {
		var r qsRow
		if err := rows.Scan(cols(&r)...); err != nil {
			return nil, err
		}
		rs = append(rs, r)
	}
	return rs, rows.Err()
}

// qsPick returns a finding per query over a line (at most qsTop per key, the worst first), each
// query_id once per Query Store interval: seen holds, per key and query_id, the interval last
// reported (kept qsKeep). Abort rows feed only qsabort, the others qsslow and qsregress.
func qsPick(rows []qsRow, seen map[string]time.Time, now time.Time) ([]finding, map[string]time.Time) {
	next := map[string]time.Time{}
	for k, at := range seen {
		if at.After(now.Add(-qsKeep)) {
			next[k] = at
		}
	}
	var fs []finding
	for _, key := range []string{"qsslow", "qsregress", "qsabort"} {
		var hits []qsRow
		for _, r := range rows {
			if r.abort != (key == "qsabort") {
				continue
			}
			over := r.ms >= qsSlowMs && r.n >= qsMinN
			switch key {
			case "qsregress":
				over = r.n >= qsMinN && r.priorN >= qsPriorN && r.priorMs > 0 && r.ms >= qsRegressX*r.priorMs && r.ms >= qsRegressMinMs
			case "qsabort":
				over = r.n >= 1
			}
			if s, ok := next[key+" "+strconv.FormatInt(r.id, 10)]; !over || ok && !r.at.After(s) {
				continue
			}
			hits = append(hits, r)
		}
		worse := func(r qsRow) float64 {
			if key == "qsregress" {
				return r.ms / r.priorMs
			}
			return r.ms
		}
		sort.Slice(hits, func(i, j int) bool {
			if a, b := worse(hits[i]), worse(hits[j]); a != b {
				return a > b
			}
			return hits[i].id < hits[j].id
		})
		if len(hits) > qsTop {
			hits = hits[:qsTop]
		}
		for _, r := range hits {
			k := key + " " + strconv.FormatInt(r.id, 10)
			next[k] = r.at
			m := fmt.Sprintf("avg %.0f ms", r.ms)
			switch key {
			case "qsregress":
				m += fmt.Sprintf(", %.1fx of %.0f ms", r.ms/r.priorMs, r.priorMs)
			case "qsabort":
				m = fmt.Sprintf("aborted or failed, max %.0f ms", r.ms)
			}
			fs = append(fs, finding{key: k, count: int(r.n), msg: m, kind: msg.Ripple})
		}
	}
	return fs, next
}
