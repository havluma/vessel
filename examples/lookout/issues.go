package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// issuer files one GitHub issue per signature (a finding's key) in the affected repository,
// labelled lookout; a signature seen again while its issue is open gets a comment, at most once
// per commentEvery. Its token is a fine-grained one with Issues: write on those repositories
// only. What it writes is the system, the signature, the count, first/last seen and a fixed
// hint: never a message text (not even cleaned: names and numbers can survive the cleaner).
type issuer struct {
	api    string            // https://api.github.com
	token  string            // LOOKOUT_ISSUES_TOKEN
	repo   string            // owner/name: where a finding goes when no route matches
	routes map[string]string // a word in the key -> owner/name (LOOKOUT_ISSUES_ROUTES)
	system string            // the watched system's name (LOOKOUT_SYSTEM)
	client *http.Client
	gh     github  // nil: the GitHub REST API at api, with token and client
	mem    *memory // what it keeps per signature (memory.md); nil: this process only

	mu   sync.Mutex
	open map[string]map[string]int // repo -> title -> open issue number (read once per repo)
}

// commentEvery: a signature's issue gets at most one comment in this time.
const commentEvery = 24 * time.Hour

// issueHint is the fixed line under every issue and comment.
const issueHint = "The lookout writes no message text here; the details (messages, stacks, requests) are in Log Analytics under this signature."

// github is what the filer needs of GitHub.
type github interface {
	openIssues(ctx context.Context, repo string) (map[string]int, error) // title -> number, label lookout
	issueState(ctx context.Context, repo string, n int) (string, error)  // "open" or "closed"
	create(ctx context.Context, repo, title, body string) (int, error)
	comment(ctx context.Context, repo string, n int, body string) error
}

// restGitHub is github over the REST API.
type restGitHub struct{ is *issuer }

func (r restGitHub) openIssues(ctx context.Context, repo string) (map[string]int, error) {
	var list []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	if err := r.is.do(ctx, "GET", "/repos/"+repo+"/issues?"+url.Values{"labels": {"lookout"}, "state": {"open"}, "per_page": {"100"}}.Encode(), nil, &list); err != nil {
		return nil, err
	}
	m := map[string]int{}
	for _, i := range list {
		m[i.Title] = i.Number
	}
	return m, nil
}

func (r restGitHub) issueState(ctx context.Context, repo string, n int) (string, error) {
	var i struct {
		State string `json:"state"`
	}
	err := r.is.do(ctx, "GET", fmt.Sprintf("/repos/%s/issues/%d", repo, n), nil, &i)
	return i.State, err
}

func (r restGitHub) create(ctx context.Context, repo, title, body string) (int, error) {
	var made struct {
		Number int `json:"number"`
	}
	err := r.is.do(ctx, "POST", "/repos/"+repo+"/issues", map[string]any{"title": title, "body": body, "labels": []string{"lookout"}}, &made)
	return made.Number, err
}

func (r restGitHub) comment(ctx context.Context, repo string, n int, body string) error {
	return r.is.do(ctx, "POST", fmt.Sprintf("/repos/%s/issues/%d/comments", repo, n), map[string]string{"body": body}, nil)
}

// routesOf reads "word=owner/name,word2=owner/name2".
func routesOf(v string) map[string]string {
	m := map[string]string{}
	for _, p := range strings.Split(v, ",") {
		if k, r, ok := strings.Cut(strings.TrimSpace(p), "="); ok && k != "" && r != "" {
			m[strings.TrimSpace(k)] = strings.TrimSpace(r)
		}
	}
	return m
}

func (is *issuer) repoFor(key string) string {
	best := ""
	for word := range is.routes {
		if strings.Contains(key, word) && len(word) > len(best) {
			best = word
		}
	}
	if best != "" {
		return is.routes[best]
	}
	return is.repo
}

func (is *issuer) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, is.api+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Authorization", "Bearer "+is.token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := is.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func title(key string) string { return "lookout: " + key }

// issueText is the whole of what an issue or a comment says: no message text, ever.
func (is *issuer) issueText(head string, f finding, e issueMem) string {
	sys := is.system
	if sys == "" {
		sys = "production"
	}
	const ts = "2006-01-02 15:04 UTC"
	return fmt.Sprintf("%s\n\n- system: %s\n- signature: `%s`\n- count this round: %d\n- first seen: %s\n- last seen: %s\n\n%s",
		head, sys, strings.ReplaceAll(f.key, "`", "'"), f.count, e.FirstUtc.UTC().Format(ts), e.LastUtc.UTC().Format(ts), issueHint)
}

// known: the key has an open issue in the open list the issuer read (and keeps up to date).
func (is *issuer) known(key string) bool {
	is.mu.Lock()
	defer is.mu.Unlock()
	return is.open[is.repoFor(key)][title(key)] != 0
}

// file is for a finding held fileAfter rounds or more (the rounds call it, see fileHeld).
// It opens the signature's issue when it has
// none open, or comments on the open one: at most once per commentEvery, and only when the
// count is at least 3× the last commented one or commentEvery has passed. A remembered issue
// is read first: closed, it is forgotten and the signature filed as new.
func (is *issuer) file(ctx context.Context, f finding, now time.Time) error {
	is.mu.Lock()
	defer is.mu.Unlock()
	repo := is.repoFor(f.key)
	if repo == "" {
		return nil
	}
	gh := is.gh
	if gh == nil {
		gh = restGitHub{is}
	}
	if is.mem == nil {
		is.mem = &memory{}
	}
	if is.open == nil {
		is.open = map[string]map[string]int{}
	}
	if is.open[repo] == nil {
		list, err := gh.openIssues(ctx, repo)
		if err != nil {
			return err
		}
		is.open[repo] = list
	}
	t := title(f.key)

	var e issueMem
	is.mem.issues(func(m map[string]issueMem) { e = m[f.key] })
	if e.Key == "" || e.FirstUtc.IsZero() {
		e = issueMem{Key: f.key, FirstUtc: now}
	}
	e.LastUtc = now
	if e.Repo != repo {
		e.Repo, e.Number = repo, 0
	}
	if e.Number == 0 {
		e.Number = is.open[repo][t]
	}
	if e.Number != 0 {
		state, err := gh.issueState(ctx, repo, e.Number)
		if err != nil {
			return err
		}
		if state == "closed" { // forget it: the signature is new again
			delete(is.open[repo], t)
			e = issueMem{Key: f.key, Repo: repo, FirstUtc: now, LastUtc: now}
		}
	}
	save := func() error {
		return is.mem.issues(func(m map[string]issueMem) { m[f.key] = e })
	}
	if e.Number != 0 {
		since := now.Sub(e.LastCommentUtc)
		if since < commentEvery || !(f.count >= 3*e.LastCount || since >= commentEvery) {
			return save() // flapping or not much more: no comment
		}
		head := fmt.Sprintf("Seen again: %d this round", f.count)
		if e.LastCount > 0 {
			head += fmt.Sprintf(" (last comment: %d)", e.LastCount)
		}
		if err := gh.comment(ctx, repo, e.Number, is.issueText(head+".", f, e)); err != nil {
			save()
			return err
		}
		e.LastCommentUtc, e.LastCount = now, f.count
		return save()
	}
	n, err := gh.create(ctx, repo, t, is.issueText("The lookout saw this in production.", f, e))
	if err != nil {
		save()
		return err
	}
	is.open[repo][t] = n
	e.Number, e.LastCommentUtc, e.LastCount = n, now, f.count
	return save()
}
