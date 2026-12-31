package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Quick adds from two goroutines, each to its own inbox, never share a name (the exists check
// alone would not keep two inboxes apart), and each inbox's names rise in the order added.
func TestInboxNamesDistinctIncreasing(t *testing.T) {
	const per = 300
	inboxes := []string{t.TempDir(), t.TempDir()}
	var wg sync.WaitGroup
	for _, inbox := range inboxes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range per {
				if err := addInbox(inbox, strconv.Itoa(i)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	seen := map[string]bool{}
	for _, inbox := range inboxes {
		ents, _ := os.ReadDir(inbox)
		var names []string
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".md") {
				names = append(names, e.Name())
			}
		}
		if len(names) != per {
			t.Fatalf("%d messages in an inbox, want %d", len(names), per)
		}
		slices.Sort(names)
		for i, n := range names {
			if seen[n] {
				t.Errorf("name %s given twice", n)
			}
			seen[n] = true
			b, _ := os.ReadFile(filepath.Join(inbox, n))
			if string(b) != strconv.Itoa(i) {
				t.Fatalf("name %d holds %q: names do not rise in the order added", i, b)
			}
		}
	}
	// Take one message (its name is freed), then two quick adds: two new names, not the freed one.
	inbox := inboxes[0]
	ents, _ := os.ReadDir(inbox)
	taken := ents[len(ents)-1].Name()
	if err := os.Remove(filepath.Join(inbox, taken)); err != nil {
		t.Fatal(err)
	}
	before := map[string]bool{}
	ents, _ = os.ReadDir(inbox)
	for _, e := range ents {
		before[e.Name()] = true
	}
	_ = addInbox(inbox, "x")
	_ = addInbox(inbox, "y")
	ents, _ = os.ReadDir(inbox)
	var added []string
	for _, e := range ents {
		if !before[e.Name()] {
			added = append(added, e.Name())
		}
	}
	if len(added) != 2 || added[0] == added[1] {
		t.Fatalf("two adds after a take gave %v, want two distinct names", added)
	}
	if slices.Contains(added, taken) {
		t.Errorf("the taken name %s was given again: %v", taken, added)
	}
}

// writeAtomic writes text to name+".tmp" and renames it to name, as addInbox does, so a
// reader never sees name created but still empty (a torn read).
func writeAtomic(t *testing.T, name, text string) {
	t.Helper()
	if err := os.WriteFile(name+".tmp", []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(name+".tmp", name); err != nil {
		t.Fatal(err)
	}
}

// A taken inbox message is removed, which frees its name; addInbox may give the next message
// that same name. The reader must read that new message, not skip it as seen.
func TestInboxReusedNameIsRead(t *testing.T) {
	defer func(p time.Duration) { turnPoll = p }(turnPoll)
	turnPoll = 20 * time.Millisecond
	inbox := t.TempDir()
	found, done := make(chan []waiting), make(chan struct{})
	defer close(done)
	name := filepath.Join(inbox, "00000000000000000001.md")
	writeAtomic(t, name, "captain: first")
	go lookForAdded("", inbox, found, func() {}, done, turnPoll)
	next := func() string {
		select {
		case w := <-found:
			return w[0].a.Text
		case <-time.After(50 * turnPoll):
			return ""
		}
	}
	if got := next(); got != "captain: first" {
		t.Fatalf("first read %q", got)
	}
	os.Remove(name)          // taken, as watchTurn does
	time.Sleep(3 * turnPoll) // a read pass sees the name gone
	writeAtomic(t, name, "captain: second")
	if got := next(); got != "captain: second" {
		t.Errorf("a message under a reused name was skipped: read %q", got)
	}
}
