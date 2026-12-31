package open

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A followed file: every line an event with its number, resumed after Last-Event-ID, then live.
func TestFollow(t *testing.T) {
	file := filepath.Join(t.TempDir(), "voice.log")
	os.WriteFile(file, []byte("one\ntwo\n"), 0o644)
	srv := httptest.NewServer(Follow(func(*http.Request) string { return file }))
	defer srv.Close()
	read := func(last string, want ...string) {
		t.Helper()
		req, _ := http.NewRequest("GET", srv.URL, nil)
		if last != "" {
			req.Header.Set("Last-Event-ID", last)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var got []string
		for len(got) < len(want) && sc.Scan() {
			if l := sc.Text(); l != "" {
				got = append(got, l)
			}
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("after %q: got %q, want %q", last, got, want)
		}
	}
	read("", "id: 1", "data: one", "id: 2", "data: two")
	go func() {
		time.Sleep(50 * time.Millisecond)
		f, _ := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0)
		f.WriteString("three\n")
		f.Close()
	}()
	read("2", "id: 3", "data: three")
	read("1", "id: 2", "data: two", "id: 3", "data: three")
}

// A follower does not hold Serve's shutdown.
func TestFollowEndsOnShutdown(t *testing.T) {
	file := filepath.Join(t.TempDir(), "voice.log")
	ctx, cancel := context.WithCancel(context.Background())
	at := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, Follow(func(*http.Request) string { return file }), Options{Addr: "127.0.0.1:0", Ready: func(a string) { at <- a }})
	}()
	resp, err := http.Get("http://" + <-at)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	t0 := time.Now()
	cancel()
	<-done
	if d := time.Since(t0); d > time.Second {
		t.Errorf("shutdown took %v", d)
	}
}
