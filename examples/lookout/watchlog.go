package main

import (
	"bufio"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/havluma/carrier/msg"
)

const maxLogLines = 300

// watchLog is the short log: the last maxLogLines lines of watch.log.
type watchLog struct {
	mu   sync.Mutex
	path string
}

func (w *watchLog) add(t time.Time, m msg.Message) {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := w.readLocked()
	lines = append(lines, msg.FormatVoice(t, m))
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
	}
	tmp := w.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		log.Printf("log: %v", err)
		return
	}
	if err := os.Rename(tmp, w.path); err != nil {
		log.Printf("log: %v", err)
	}
}

func (w *watchLog) readLocked() []string {
	f, err := os.Open(w.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			lines = append(lines, s)
		}
	}
	return lines
}

func (w *watchLog) tail(n int) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := w.readLocked()
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}
