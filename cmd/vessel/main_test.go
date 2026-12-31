package main

import (
	"bytes"
	"strings"
	"testing"
)

func runArgs(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestUsage(t *testing.T) {
	if code, _, e := runArgs(t); code != 2 || !strings.Contains(e, "usage") {
		t.Fatalf("no args: %d %q", code, e)
	}
	if code, _, e := runArgs(t, "fly"); code != 2 || !strings.Contains(e, `unknown command "fly"`) {
		t.Fatalf("unknown: %d %q", code, e)
	}
	if code, o, _ := runArgs(t, "help"); code != 0 || !strings.Contains(o, "serve") || strings.Contains(o, "wait add") {
		t.Fatalf("help: %d %q", code, o)
	}
}
