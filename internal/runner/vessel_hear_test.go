package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/havluma/carrier/msg"
	"github.com/havluma/oar"
	"github.com/havluma/vessel"
)

// Ears lift only what the model names, whole and with its why, once; a sibling's word pokes them.
func TestHear(t *testing.T) {
	sea := t.TempDir()
	a, b := filepath.Join(sea, "a"), filepath.Join(sea, "b")
	for _, d := range []string{filepath.Join(a, "run"), b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	toml := "[vessel]\nname = \"a\"\npurpose = \"keeps X\"\n[listen]\nmodel = \"claude-haiku-5-5\"\nprompt = \"\"\"\nYou are the ears. # not a comment\nLift what is about X.\n\"\"\"\nskip = [\"state\", \"words\"]\n"
	if err := os.WriteFile(filepath.Join(a, "vessel.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(b, "PURPOSE.md"), []byte("# keeps Y\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ma, _ := vessel.Read(a)
	if !strings.Contains(ma.Listen.Prompt, "# not a comment\nLift") || !ma.Hears() {
		t.Fatalf("listen %+v", ma.Listen)
	}
	ta := newApp(t, "")
	ta.login(t)
	fake := &fakeModel{steps: []oar.Response{says("1 · X changes for a")}}
	ta.client = fake
	ctx := context.Background()
	if code := ta.main(ctx, []string{"hear", a}); code != 0 { // new ears hear from now
		t.Fatal(ta.err.String())
	}
	mb, _ := vessel.Read(b)
	long := "X changed: " + strings.Repeat("x", 3500)
	_ = vessel.Say(b, mb, msg.Made, "", long)
	_ = vessel.Say(b, mb, msg.Made, "", "Y changed")
	_ = vessel.Say(b, mb, msg.Made, "state", "X still green")
	_ = vessel.Say(a, ma, msg.Made, "", "X is mine")
	if _, err := os.Stat(filepath.Join(a, "run", vessel.HearPoke)); err != nil {
		t.Error("b's word left no poke for a")
	}
	if code := ta.main(ctx, []string{"hear", a}); code != 0 {
		t.Fatal(ta.err.String())
	}
	if code := ta.main(ctx, []string{"hear", a}); code != 0 || len(fake.reqs) != 1 {
		t.Fatalf("calls %d: %s", len(fake.reqs), ta.err.String())
	}
	if p := fake.reqs[0].Messages[0].Content[0].Text; !strings.Contains(p, "2 ") || strings.Contains(p, "3 ") || !strings.Contains(p, long) {
		t.Errorf("asked %.200q", p)
	}
	ins, _ := filepath.Glob(filepath.Join(a, "run", "inbox", "*.md"))
	if len(ins) != 1 {
		t.Fatalf("inbox %v", ins)
	}
	in, _ := os.ReadFile(ins[0])
	if s := string(in); !strings.HasPrefix(s, HopMark) || !strings.Contains(s, long+"\n  why: X changes for a") || strings.Contains(s, "Y changed") {
		t.Errorf("inbox %.300q", s)
	}
	if _, err := os.Stat(filepath.Join(a, "run", vessel.HearPoke)); err == nil {
		t.Error("the poke is left")
	}
	if l, _ := os.ReadFile(filepath.Join(a, "run", "hear.log")); !strings.Contains(string(l), "1 calls, lifted 1, ~") {
		t.Errorf("hear.log %q", l)
	}
}

// A marks line is kept and left out of the answer; ten marks teach the ears, and the next hear prompt reads it.
func TestEarsLearn(t *testing.T) {
	sea := t.TempDir()
	a, b := filepath.Join(sea, "a"), filepath.Join(sea, "b")
	run := filepath.Join(a, "run")
	for _, d := range []string{run, b} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(a, "vessel.toml"), []byte("[vessel]\nname = \"a\"\npurpose = \"keeps X\"\n[listen]\nmodel = \"claude-haiku-5-5\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(b, "PURPOSE.md"), []byte("# keeps Y\n"), 0o644)
	if got := keepLifted(run, []string{"X moved", "Y green"}); got[1] != "2. Y green" {
		t.Fatalf("numbered %q", got)
	}
	if got := earsMarks(run, "Did X.\n**ears: useful 1; noise 2; missed the X deploy**"); got != "Did X." {
		t.Errorf("answer %q", got)
	}
	for i := range 9 {
		earsMarks(run, fmt.Sprintf("ok\nears: useful -; noise -; missed thing %d", i))
	}
	marks, _ := os.ReadFile(filepath.Join(run, hearMarks))
	if !strings.HasPrefix(strings.SplitN(string(marks), "\n", 2)[1], `{"time"`) || !strings.Contains(string(marks), `"Useful":["X moved"],"Noise":["Y green"],"Missed":"the X deploy"}`) {
		t.Fatalf("marks %s", marks)
	}
	ta := newApp(t, "")
	ta.login(t)
	fake := &fakeModel{steps: []oar.Response{says("lift more: X deploys\nexample: X moved"), says("1 · X")}}
	ta.client = fake
	ctx := context.Background()
	if code := ta.main(ctx, []string{"hear", a}); code != 0 || len(fake.reqs) != 1 { // learn; new ears hear from now
		t.Fatalf("calls %d: %s", len(fake.reqs), ta.err.String())
	}
	mb, _ := vessel.Read(b)
	_ = vessel.Say(b, mb, msg.Made, "", "X deploys at 5")
	if code := ta.main(ctx, []string{"hear", a}); code != 0 || len(fake.reqs) != 2 { // no new marks: no learn
		t.Fatalf("calls %d: %s", len(fake.reqs), ta.err.String())
	}
	if p := fake.reqs[0].Messages[0].Content[0].Text; !strings.Contains(p, "the X deploy") || strings.Count(p, `{"time"`) != 10 {
		t.Errorf("learn asked %.300q", p)
	}
	if s := fake.reqs[1].System; !strings.Contains(s, "lift more: X deploys") {
		t.Errorf("hear prompt %.500q", s)
	}
	ins, _ := filepath.Glob(filepath.Join(run, "inbox", "*.md"))
	if in, _ := os.ReadFile(ins[0]); !strings.Contains(string(in), "1. ") || !strings.Contains(string(in), marksAsk) {
		t.Errorf("inbox %q", in)
	}
	if l, _ := os.ReadFile(filepath.Join(run, "hear.log")); !strings.Contains(string(l), "learn: 10 marks") {
		t.Errorf("hear.log %q", l)
	}
}
