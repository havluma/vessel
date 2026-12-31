// Command lookout is the lookout vessel's own program: its opens (package
// github.com/havluma/vessel/open) with a watcher beside it. It runs in a container, awake
// while the laptops sleep, and
//
//   - watches one production system read-only (its Log Analytics workspace, with the container's
//     managed identity, and the URLs that must answer), writes one raw line per round (keys and
//     counts) to a short log (watch.log) in the vessel's folder and hands it to the vessel, which
//     judges it with its purpose (memory.md, voice.log);
//   - opens what its vessel.toml declares ([open.say], kind say: POST /say with the bearer token
//     in LOOKOUT_TOKEN), hands each message to the vessel (the oar, in this process) and replies;
//     and [open.outbox] (GET /outbox?after=<id>, the same token): what its say tool said.
//
// `vessel pack examples/lookout` builds it as the image's runner, started as
// `/runner serve /vessel`; here that word is optional: lookout [flags] [serve] [<dir>].
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/havluma/oar"
	"github.com/havluma/vessel"
	"github.com/havluma/vessel/open"
)

const name = "lookout"

// dryRunner answers without a model: what the log holds, so the whole path can be tried.
func dryRunner(l *watchLog) open.Runner {
	return func(ctx context.Context, line string) (string, error) {
		lines := l.tail(5)
		return fmt.Sprintf("dry run, no model. You said: %s\nThe log has %d recent lines:\n%s",
			line, len(lines), strings.Join(lines, "\n")), nil
	}
}

func env(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// listOf is a comma list (LOOKOUT_URLS), blanks dropped.
func listOf(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// newWatcher reads the watcher's environment: LOOKOUT_WORKSPACE is needed, it has no default,
// so a lookout watches only what its host names. LOOKOUT_SQLDB (an Azure SQL database's
// resource id) adds the database metrics check, LOOKOUT_SQL (server/database) the Query Store
// check (LOOKOUT_SQL_AUTH: its fedauth, ActiveDirectoryDefault for a local run); empty, skipped.
// LOOKOUT_SUBSCRIPTION (default: the subscription in LOOKOUT_SQLDB) adds the Service Health check.
func newWatcher(getenv func(string) string, wl *watchLog, every time.Duration, now time.Time) (*watcher, error) {
	ws := strings.TrimSpace(getenv("LOOKOUT_WORKSPACE"))
	if ws == "" {
		return nil, errors.New("LOOKOUT_WORKSPACE is not set: the Log Analytics workspace id to watch")
	}
	w := &watcher{
		laAPI:     "https://api.loganalytics.io",
		workspace: ws,
		armAPI:    "https://management.azure.com",
		sqldb:     strings.TrimSpace(getenv("LOOKOUT_SQLDB")),
		urls:      listOf(getenv("LOOKOUT_URLS")),
		id: &identity{endpoint: getenv("IDENTITY_ENDPOINT"), header: getenv("IDENTITY_HEADER"),
			clientID: strings.TrimSpace(getenv("AZURE_CLIENT_ID")), client: &http.Client{Timeout: 30 * time.Second}},
		client: &http.Client{Timeout: 60 * time.Second},
		up: &http.Client{Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		log:   wl,
		since: now.Add(-every),
	}
	if w.sub = strings.TrimSpace(getenv("LOOKOUT_SUBSCRIPTION")); w.sub == "" {
		w.sub = subOf(w.sqldb)
	}
	if s := strings.TrimSpace(getenv("LOOKOUT_SQL")); s != "" {
		dsn, err := qsDSN(s, strings.TrimSpace(getenv("LOOKOUT_SQL_AUTH")), w.id.clientID)
		if err != nil {
			return nil, err
		}
		w.sqlDSN = dsn
	}
	if tok := getenv("LOOKOUT_ISSUES_TOKEN"); tok != "" {
		w.issues = &issuer{api: "https://api.github.com", token: tok, repo: strings.TrimSpace(getenv("LOOKOUT_ISSUES_REPO")),
			routes: routesOf(getenv("LOOKOUT_ISSUES_ROUTES")), system: strings.TrimSpace(getenv("LOOKOUT_SYSTEM")),
			client: &http.Client{Timeout: 30 * time.Second}}
	}
	return w, nil
}

func main() {
	dry := flag.Bool("dry-run", false, "no model and no watcher: answer from the log (to try the path)")
	certFile := flag.String("cert", "", "TLS certificate file (PEM); with --key it speaks HTTPS, else plain HTTP")
	keyFile := flag.String("key", "", "the certificate's private key file (PEM)")
	flag.Parse()
	args := flag.Args()
	if len(args) >= 1 && args[0] == "serve" {
		args = args[1:]
	}
	dir := env("LOOKOUT_DIR", ".")
	if len(args) > 0 {
		dir = args[0]
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		log.Fatal(err)
	}
	m, err := vessel.Read(dir)
	if err != nil {
		log.Fatal(err)
	}
	wl := &watchLog{path: filepath.Join(dir, "watch.log")}
	mem := &memory{} // one lock for every write of memory.md: the say conversations and the watcher
	if m.Memory != "" {
		mem.path = filepath.Join(dir, filepath.FromSlash(m.Memory))
	}
	ob := &outbox{path: filepath.Join(dir, "outbox.jsonl")} // what it says, for GET /outbox
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var run open.Runner
	if *dry {
		run = dryRunner(wl)
		log.Print("dry run: no model, no watcher")
	} else {
		run = session(dir, oar.Config{Model: vessel.ModelOf(m, env("LOOKOUT_MODEL", "")), ReadOnly: true, MaxSteps: m.MaxSteps()}, mem, ob)
		every, err := time.ParseDuration(env("LOOKOUT_EVERY", "1h"))
		if err != nil || every < time.Minute {
			log.Fatal("LOOKOUT_EVERY must be a duration of a minute or more")
		}
		w, err := newWatcher(os.Getenv, wl, every, time.Now())
		if err != nil {
			log.Fatal(err)
		}
		if w.issues != nil {
			w.issues.mem = mem
		}
		w.judge = mem.alone(run) // each round goes to the vessel, never beside a /say talk
		run = mem.shared(run)
		go w.run(ctx, every) // its own loop: /say answers meanwhile (not while a round is judged)
	}

	open.Register("say", concurrentSay(run))
	open.Register("outbox", outboxKind(ob))
	opens, err := open.Frame{Dir: dir, Manifest: m, Env: os.Getenv}.Handler()
	if err != nil {
		log.Fatal(err)
	}
	addr := ":" + env("PORT", "8080")
	err = open.Serve(ctx, opens, open.Options{Addr: addr, CertFile: *certFile, KeyFile: *keyFile,
		Ready: func(at string) { log.Printf("%s listens on %s (folder %s)", name, at, dir) }})
	if err != nil {
		log.Fatal(err)
	}
}
