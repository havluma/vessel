package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A rest gives way when a message comes in the inbox, and only then.
func TestRestYieldsToMessage(t *testing.T) {
	inbox := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go yieldRest(ctx, cancel, inbox)
	select {
	case <-ctx.Done():
		t.Fatal("the rest gave way to nothing")
	case <-time.After(600 * time.Millisecond):
	}
	if err := os.WriteFile(filepath.Join(inbox, "1.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the rest did not give way to a message")
	}
}
