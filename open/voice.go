package open

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// FollowEvery is how often a followed file is looked at for new lines (a stat; read on change).
const FollowEvery = 200 * time.Millisecond

// Voice is the kind voice: GET at the open's path, the vessel's voice (voice.log) as Server-Sent
// Events (Follow).
func Voice() Kind {
	return Kind{New: func(v Vessel) (http.Handler, error) {
		file := v.Manifest.VoiceFile(v.Dir)
		return Follow(func(*http.Request) string { return file }), nil
	}}
}

// closingKey holds, in a request's context, the channel Serve closes when its shutdown begins.
type closingKey struct{}

// Follow serves GET as Server-Sent Events of the append-only file that file names for the
// request ("": 404): one event per whole line, its line number (from 1) the id; the lines after
// Last-Event-ID (all without it), then each line as it is written, until the client goes. A
// file that shrank was replaced: it is followed from its first line again.
func Follow(file func(*http.Request) string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		path := file(r)
		if path == "" {
			http.NotFound(w, r)
			return
		}
		after, _ := strconv.Atoi(r.Header.Get("Last-Event-ID"))
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flush := func() {
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		flush()
		tick := time.NewTicker(FollowEvery)
		defer tick.Stop()
		var off int64
		n := 0
		closing, _ := r.Context().Value(closingKey{}).(chan struct{})
		for {
			if st, err := os.Stat(path); err == nil && st.Size() != off {
				if st.Size() < off {
					off, n, after = 0, 0, 0
				}
				if f, err := os.Open(path); err == nil {
					f.Seek(off, io.SeekStart)
					b, _ := io.ReadAll(f)
					f.Close()
					b = b[:bytes.LastIndexByte(b, '\n')+1]
					off += int64(len(b))
					for _, l := range bytes.SplitAfter(b, []byte("\n")) {
						if len(l) == 0 {
							continue
						}
						if n++; n > after {
							fmt.Fprintf(w, "id: %d\ndata: %s\n\n", n, bytes.TrimRight(l, "\r\n"))
						}
					}
					flush()
				}
			}
			select {
			case <-r.Context().Done():
				return
			case <-closing:
				return
			case <-tick.C:
			}
		}
	})
}
