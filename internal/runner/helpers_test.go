package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/havluma/oar"
)

// fakeModel answers each call with the next of its steps, and keeps the
// requests.
type fakeModel struct {
	mu    sync.Mutex
	steps []oar.Response
	reqs  []oar.Request
}

func (f *fakeModel) Stream(_ context.Context, req oar.Request, _ func(oar.Delta)) (oar.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	req.Messages = append([]oar.Message(nil), req.Messages...)
	f.reqs = append(f.reqs, req)
	i := len(f.reqs) - 1
	if i >= len(f.steps) {
		return says("done"), nil
	}
	return f.steps[i], nil
}

func says(text string) oar.Response {
	return oar.Response{StopReason: "end_turn", Message: oar.Message{Role: "assistant", Content: []oar.Block{{Type: "text", Text: text}}}}
}

func calls(id, tool string, args any) oar.Response {
	in, _ := json.Marshal(args)
	return oar.Response{StopReason: "tool_use", Message: oar.Message{Role: "assistant", Content: []oar.Block{{Type: "tool_use", ID: id, Name: tool, Input: in}}}}
}

// testApp is the command with its own folder (OAR_HOME), environment and
// streams.
type testApp struct {
	*app
	home     string
	vars     map[string]string
	out, err bytes.Buffer
}

func newApp(t *testing.T, stdin string) *testApp {
	t.Helper()
	ta := &testApp{home: t.TempDir(), vars: map[string]string{}}
	ta.vars["OAR_HOME"] = ta.home
	ta.app = &app{in: strings.NewReader(stdin), env: func(k string) string { return ta.vars[k] }, environ: []string{"PATH=" + os.Getenv("PATH")}, stdinIsTerminal: stdin == ""}
	ta.app.out, ta.app.errOut = &ta.out, &ta.err
	return ta
}

func (ta *testApp) settings(t *testing.T, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(ta.home, "config.json"), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (ta *testApp) login(t *testing.T) {
	t.Helper()
	later := time.Now().Add(time.Hour).UnixMilli()
	s := fmt.Sprintf(`{"anthropic":{"type":"oauth","access":"sk-ant-oat-secret","refresh":"sk-ant-ort-secret","expires":%d}}`, later)
	if err := os.WriteFile(filepath.Join(ta.home, "auth.json"), []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

// main runs the command in args as the vessel command does, and gives its exit code
// (0 done, 1 failed, 2 called wrong); what failed goes to its stderr.
func (ta *testApp) main(ctx context.Context, args []string) int {
	err := ta.app.run(ctx, args[0], args[1:])
	var u usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &u):
		fmt.Fprintln(&ta.err, "vessel:", err)
		return 2
	}
	fmt.Fprintln(&ta.err, "vessel:", err)
	return 1
}
