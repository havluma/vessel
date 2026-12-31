package fardluma

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/havluma/oar"
)

// gate is a model that blocks until signalled, then answers or fails.
type gate struct {
	open chan struct{}
	fail bool
}

func (g *gate) Stream(ctx context.Context, _ oar.Request, _ func(oar.Delta)) (oar.Response, error) {
	select {
	case <-g.open:
	case <-ctx.Done():
		return oar.Response{}, ctx.Err()
	}
	if g.fail {
		return oar.Response{}, errors.New("the model fell over")
	}
	text := `{"text": "A new shore.", "ask": true, "frames": ["a\nb", "c\nd"]}`
	return oar.Response{StopReason: "end_turn", Message: oar.Message{Role: "assistant", Content: []oar.Block{{Type: "text", Text: text}}}}, nil
}

// sailTo posts a name on a real server and opens the streamed GET; it gives the body as it comes.
func sailTo(t *testing.T, g *gate) (*bufio.Reader, *http.Response) {
	t.Helper()
	s := &Sea{Trunk: Trunk("You are the sea."), Caps: open, Cfg: oar.Config{Client: g, Model: "claude-haiku-test"}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.PostForm(srv.URL+"/", url.Values{"say": {"Alba"}})
	if err != nil || res.StatusCode != http.StatusSeeOther {
		t.Fatalf("post: %v %v", err, res)
	}
	res.Body.Close()
	res, err = c.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	if res.ContentLength != -1 || res.Header.Get("X-Accel-Buffering") != "no" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
		t.Errorf("not streamed: %d %v", res.ContentLength, res.Header)
	}
	return bufio.NewReader(res.Body), res
}

// readUntil reads the stream up to want, or fails after a while.
func readUntil(t *testing.T, r *bufio.Reader, want string) string {
	t.Helper()
	got := make(chan string, 1)
	go func() {
		var sb strings.Builder
		for !strings.Contains(sb.String(), want) {
			l, err := r.ReadString('\n')
			sb.WriteString(l)
			if err != nil {
				break
			}
		}
		got <- sb.String()
	}()
	select {
	case s := <-got:
		if !strings.Contains(s, want) {
			t.Fatalf("no %q in\n%s", want, s)
		}
		return s
	case <-time.After(5 * time.Second):
		t.Fatalf("%q did not come", want)
		return ""
	}
}

// The waiting block comes before the model answers; the new page after it, in the same response.
func TestStreamWaitsFirst(t *testing.T) {
	g := &gate{open: make(chan struct{})}
	r, _ := sailTo(t, g)
	head := readUntil(t, r, `<div class="wait"`)
	head += readUntil(t, r, "</div>")
	if !strings.Contains(head, "…") || !strings.Contains(head, `class="scene"`) || strings.Contains(head, "A new shore.") || strings.Contains(head, "<form") {
		t.Errorf("the waiting block:\n%s", head)
	}
	close(g.open)
	rest, _ := io.ReadAll(r)
	body := string(rest)
	if !strings.Contains(body, `<div class="new">`) || !strings.Contains(body, "A new shore.") || !strings.Contains(body, `name="say"`) || !strings.HasSuffix(strings.TrimSpace(body), "</html>") {
		t.Errorf("the new page:\n%s", body)
	}
}

// A model that fails mid-stream: the calm text in the stream, no form.
func TestStreamModelFails(t *testing.T) {
	g := &gate{open: make(chan struct{}), fail: true}
	r, res := sailTo(t, g)
	readUntil(t, r, `<div class="wait"`)
	close(g.open)
	rest, _ := io.ReadAll(r)
	body := string(rest)
	if res.StatusCode != 200 || !strings.Contains(body, `<div class="new">`) || !strings.Contains(body, "The sea is quiet just now.") || strings.Contains(body, `name="say"`) {
		t.Errorf("%d\n%s", res.StatusCode, body)
	}
}
