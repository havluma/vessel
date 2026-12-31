package open

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func echo(name string) Kind {
	return Kind{New: func(v Vessel) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, name+" "+v.Open.Name) }), nil
	}}
}

func get(h http.Handler, path, token string) (int, string) {
	r := httptest.NewRequest("GET", path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// The longest prefix wins, at a /; /healthz is the host's; a path nobody owns is 404.
func TestPrefixRouting(t *testing.T) {
	Register("echo", echo("echo"))
	opens, err := Parse(`
[open.root]
kind = "echo"
public = true
path = "/"
[open.api]
kind = "echo"
public = true
path = "/api/"
[open.deep]
kind = "echo"
public = true
path = "/api/v2"
`)
	if err != nil {
		t.Fatal(err)
	}
	h, err := Frame{Record: func(string) {}}.handler(opens)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/": "echo root", "/nothing": "echo root", "/api": "echo api", "/api/x": "echo api",
		"/apix": "echo root", "/api/v2": "echo deep", "/api/v2/models": "echo deep", "/api/v23": "echo api",
		"/healthz": "ok\n",
	} {
		if _, got := get(h, path, ""); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
	opens, _ = Parse("[open.say]\nkind = \"echo\"\npublic = true\n")
	h, _ = Frame{Record: func(string) {}}.handler(opens)
	if code, _ := get(h, "/", ""); code != 404 {
		t.Errorf("a path nobody owns: %d", code)
	}
	if _, got := get(h, "/say/x", ""); got != "echo say" {
		t.Errorf("the default path /<name>: %q", got)
	}
}

// Exactly one of public and token; the token is checked, its variable must be set.
func TestTokenOrPublic(t *testing.T) {
	for _, bad := range []string{
		"[open.a]\nkind = \"say\"\n",
		"[open.a]\nkind = \"say\"\npublic = true\ntoken = \"T\"\n",
		"[open.a]\nkind = \"say\"\npublic = false\n",
		"[open.a]\nkind = \"say\"\npublic = true\npath = \"/healthz\"\n",
		"[open.a]\nkind = \"say\"\npublic = true\npath = \"/x/*\"\n",
		"[open.a]\nkind = \"say\"\npublic = true\nlimits = { size = \"lots\" }\n",
		"[open.a]\nkind = \"say\"\npublic = true\n[open.b]\nkind = \"say\"\npublic = true\npath = \"/a\"\n",
		"[doors]\nsay = \"T\"\n",
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("no error for\n%s", bad)
		}
	}
	Register("echo", echo("echo"))
	opens, err := Parse("[open.say]\nkind = \"echo\"\ntoken = \"T\"\nlimits = { size = \"4k\", rate = \"60/min\", time = \"90s\" }\n")
	if err != nil || opens[0].Limits.Size != 4096 || opens[0].Limits.Rate != 60 || opens[0].Path != "/say" {
		t.Fatalf("%+v %v", opens, err)
	}
	if _, err := (Frame{Env: func(string) string { return "" }}).handler(opens); err == nil || !strings.Contains(err.Error(), `"T"`) {
		t.Errorf("an unset token: %v", err)
	}
	h, _ := Frame{Env: func(string) string { return "secret" }, Record: func(string) {}}.handler(opens)
	if code, _ := get(h, "/say", ""); code != 401 {
		t.Errorf("no token: %d", code)
	}
	if code, _ := get(h, "/say", "wrong"); code != 401 {
		t.Errorf("a wrong token: %d", code)
	}
	if code, got := get(h, "/say", "secret"); code != 200 || got != "echo say" {
		t.Errorf("the token: %d %q", code, got)
	}
}

// A kind with no code stops the start.
func TestUnknownKind(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "vessel.toml"), []byte("[vessel]\nname = \"v\"\npurpose = \"p\"\n[open.pages]\nkind = \"nowhere\"\npublic = true\n"), 0o644)
	if _, err := (Frame{Dir: dir}).Handler(); err == nil || !strings.Contains(err.Error(), `kind "nowhere"`) {
		t.Fatalf("%v", err)
	}
}

// A rate over its limit answers calmly (429), in the kind's form when it has one.
func TestRate(t *testing.T) {
	Register("echo", echo("echo"))
	opens, _ := Parse("[open.a]\nkind = \"echo\"\npublic = true\nlimits = { rate = \"2/min\" }\n")
	var lines []string
	h, _ := Frame{Record: func(l string) { lines = append(lines, l) }}.handler(opens)
	for i, want := range []int{200, 200, 429} {
		if code, _ := get(h, "/a", ""); code != want {
			t.Errorf("request %d: %d", i, code)
		}
	}
	if len(lines) != 3 || !strings.Contains(lines[2], "open=a outcome=429") {
		t.Errorf("records: %q", lines)
	}
}

// The example vessels' manifests read.
func TestExamples(t *testing.T) {
	for _, v := range []string{"fardluma", "lookout", "utter", "wick"} {
		opens, err := Read(filepath.Join("..", "examples", v))
		if err != nil {
			t.Errorf("%s: %v", v, err)
		}
		t.Logf("%s: %+v", v, opens)
	}
}

// HandlerOf serves opens a program declares itself; nothing declared does not start; the token
// comes from the frame's Env; a stream flushes through the frame.
func TestHandlerOf(t *testing.T) {
	if _, err := (Frame{}).HandlerOf(nil); err == nil {
		t.Fatal("no opens started")
	}
	Register("stream", Kind{New: func(v Vessel) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, "a")
			w.(http.Flusher).Flush()
			io.WriteString(w, "b")
		}), nil
	}})
	opens, err := Parse("[open.s]\nkind = \"stream\"\ntoken = \"T\"\npath = \"/v1/s\"\n")
	if err != nil {
		t.Fatal(err)
	}
	h, err := Frame{Env: func(string) string { return "secret" }, Record: func(string) {}}.HandlerOf(opens)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := get(h, "/v1/s", "wrong"); c != 401 {
		t.Errorf("wrong token: %d", c)
	}
	if c, b := get(h, "/v1/s", "secret"); c != 200 || b != "ab" {
		t.Errorf("stream: %d %q", c, b)
	}
	if c, _ := get(h, "/v1/other", "secret"); c != 404 {
		t.Errorf("undeclared: %d", c)
	}
}
