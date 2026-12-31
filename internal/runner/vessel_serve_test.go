package runner

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/oar"
	"github.com/havluma/vessel/open"
)

// The say open: 401 without the token, the vessel's reply as a carrier message with it.
func TestVesselServe(t *testing.T) {
	dir := testVessel(t)
	sayOpen(t, dir)
	ta := newApp(t, "")
	ta.login(t)
	ta.vars["VESSEL_TOKEN"] = "open-token"
	ta.client = &fakeModel{steps: []oar.Response{says("the light is on")}}
	at := make(chan string, 1)
	ta.ready = func(addr string) { at <- addr }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- ta.main(ctx, []string{"serve", dir, "--addr", "127.0.0.1:0"}) }()
	var url string
	select {
	case url = <-at:
	case code := <-done:
		t.Fatalf("%d %s", code, ta.err.String())
	}
	post := func(token string) (int, string) {
		req, _ := http.NewRequest("POST", "http://"+url+"/say", strings.NewReader("[ask from the harbor]\nis it lit?"))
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
	if code, _ := post(""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if resp, err := http.Get("http://" + url + "/voice.log"); err != nil || resp.StatusCode != 404 {
		t.Errorf("an undeclared path: %v %v", resp, err)
	}
	if code, body := post("open-token"); code != 200 || body != "[tell from wick → the harbor]\nthe light is on\n" {
		t.Errorf("%d %q", code, body)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("%d %s", code, ta.err.String())
	}
}

// Without a declared open, or without its token, nothing is served.
func TestVesselServeNeedsOpens(t *testing.T) {
	ta := newApp(t, "")
	dir := testVessel(t)
	if code := ta.main(context.Background(), []string{"serve", dir}); code != 1 || !strings.Contains(ta.err.String(), "declares no opens") {
		t.Fatalf("%d %s", code, ta.err.String())
	}
	sayOpen(t, dir)
	ta = newApp(t, "")
	if code := ta.main(context.Background(), []string{"serve", dir}); code != 1 || !strings.Contains(ta.err.String(), "VESSEL_TOKEN") {
		t.Fatalf("%d %s", code, ta.err.String())
	}
}

// sayOpen declares the say open in the vessel's manifest, its token in VESSEL_TOKEN.
func sayOpen(t *testing.T, dir string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, "vessel.toml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	f.WriteString("\n[open.say]\nkind  = \"say\"\ntoken = \"VESSEL_TOKEN\"  # the variable's name\n")
}

// An open of a kind a program registers (pages): at /, public, /healthz beside it; a kind
// nobody registered stops serve.
func TestVesselServePages(t *testing.T) {
	open.Register("test-pages", open.Kind{New: func(v open.Vessel) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "a page of "+v.Manifest.Name) }), nil
	}})
	dir := testVessel(t)
	f, _ := os.OpenFile(filepath.Join(dir, "vessel.toml"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("\n[open.pages]\nkind = \"test-pages\"\npublic = true\npath = \"/\"\n")
	f.Close()
	ta := newApp(t, "")
	at := make(chan string, 1)
	ta.ready = func(addr string) { at <- addr }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- ta.main(ctx, []string{"serve", dir, "--addr", "127.0.0.1:0"}) }()
	var url string
	select {
	case url = <-at:
	case code := <-done:
		t.Fatalf("%d %s", code, ta.err.String())
	}
	for path, want := range map[string]string{"/": "a page of wick", "/healthz": "ok\n"} {
		resp, err := http.Get("http://" + url + path)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if string(b) != want {
			t.Errorf("%s: %q", path, b)
		}
	}
	cancel()
	<-done

	os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte(strings.Replace(readFile(t, filepath.Join(dir, "vessel.toml")), "test-pages", "nowhere", 1)), 0o644)
	ta = newApp(t, "")
	if code := ta.main(context.Background(), []string{"serve", dir}); code != 1 || !strings.Contains(ta.err.String(), `kind "nowhere"`) {
		t.Fatalf("%d %s", code, ta.err.String())
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
