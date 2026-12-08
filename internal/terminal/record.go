package terminal

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// recorder writes one asciicast v2 file per session when terminal.recordSessions is enabled
// (docs/modules/terminal.md §6, TD-034). Output and keystrokes are stored as timestamped events, which is what
// `asciinema play <file>` reads; the file is opened 0600 inside a 0700 directory because a terminal transcript
// carries everything that appeared on screen, secrets included.
//
// A nil *recorder is valid and does nothing: the manager keeps one even when recording is off, so the hot paths
// (publish, pumpInput) need no branch.
type recorder struct {
	mu     sync.Mutex
	f      *os.File
	start  time.Time
	closed bool
}

// asciicastHeader is the first line of an asciicast v2 file.
type asciicastHeader struct {
	Version   int               `json:"version"`
	Width     uint16            `json:"width"`
	Height    uint16            `json:"height"`
	Timestamp int64             `json:"timestamp"`
	Env       map[string]string `json:"env,omitempty"`
}

// newRecorder creates <dir>/<utc>-<session>.cast and writes the header. The directory is created 0700 on first use;
// a recording failure is reported to the caller, which logs it and keeps the session running.
func newRecorder(dir, id string, cols, rows uint16) (*recorder, string, error) {
	if dir == "" {
		return nil, "", fmt.Errorf("terminal: no recording directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", err
	}
	name := time.Now().UTC().Format("20060102T150405Z") + "-" + id + ".cast"
	full := filepath.Join(dir, name)
	f, err := os.OpenFile(full, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, "", err
	}
	r := &recorder{f: f, start: time.Now()}
	hdr, err := json.Marshal(asciicastHeader{
		Version: 2, Width: cols, Height: rows, Timestamp: r.start.Unix(),
		Env: map[string]string{"TERM": "xterm-256color"},
	})
	if err == nil {
		_, err = f.Write(append(hdr, '\n'))
	}
	if err != nil {
		_ = f.Close()
		_ = os.Remove(full)
		return nil, "", err
	}
	return r, full, nil
}

// write appends one [seconds, "o"|"i", data] event. Writes are unbuffered so a crash loses at most the event in
// flight, and a disk error never breaks the terminal: the session keeps running without its transcript.
func (r *recorder) write(kind string, p []byte) {
	if r == nil || len(p) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	line, err := json.Marshal([]any{time.Since(r.start).Seconds(), kind, string(p)})
	if err != nil {
		return
	}
	_, _ = r.f.Write(append(line, '\n'))
}

func (r *recorder) output(p []byte) { r.write("o", p) }
func (r *recorder) input(p []byte)  { r.write("i", p) }

// Close flushes nothing (writes are direct) and makes later events no-ops.
func (r *recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	_ = r.f.Close()
}
