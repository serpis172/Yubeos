// Package fsworker is stage 2 of the per-user file isolation design (docs/adr/0015-fsworker.md): a small process
// started by yubeos-priv with one Linux account's credentials, driven over a socketpair by yubeosd. The kernel then
// enforces that account's permissions, which is what makes the File Explorer agree with SMB/NFS.
//
// Containment is not a string check here: every path is relative to a root opened with os.OpenRoot, so "..", absolute
// paths and symlinks that leave the root fail at the kernel-assisted layer (openat2 on Linux). Bulk data never travels
// through the JSON frames: open hands back a real file descriptor over SCM_RIGHTS and the daemon streams it.
package fsworker

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

const (
	// MaxFrame bounds one JSON frame in either direction. A listing of 2 000 long names stays well below it.
	MaxFrame = 1 << 20
	// IdleTimeout is how long a worker waits for a request before exiting (ADR-0015: idle-killed after 5 minutes).
	IdleTimeout = 5 * time.Minute
	// MaxListing is the largest page a list request may ask for.
	MaxListing = 2000
)

// Operations accepted by the worker. There is deliberately no way to run a program or to name a descriptor: the
// worker only acts inside a root the daemon names and only with the permissions of the account it runs as.
const (
	OpPing     = "ping"
	OpList     = "list"
	OpStat     = "stat"
	OpOpen     = "open"
	OpMkdir    = "mkdir"
	OpRename   = "rename"
	OpRemove   = "remove"
	OpShutdown = "shutdown"
)

// Request is one worker command. Root is an absolute path opened per request with os.OpenRoot; Path and Target are
// relative to it.
type Request struct {
	Op        string `json:"op"`
	Root      string `json:"root,omitempty"`
	Path      string `json:"path,omitempty"`
	Target    string `json:"target,omitempty"`
	Limit     int    `json:"limit,omitempty"`
	After     string `json:"after,omitempty"`
	Sort      string `json:"sort,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	// Flags are os.Open flags for `open`, masked by the worker to read/write/create/exclusive/truncate/append.
	Flags int `json:"flags,omitempty"`
}

// Response is the worker's answer. FD is true when a file descriptor follows the frame over SCM_RIGHTS.
type Response struct {
	Error   string  `json:"error,omitempty"`
	Code    string  `json:"code,omitempty"` // not-found | exists | denied | invalid | internal
	Entry   *Entry  `json:"entry,omitempty"`
	Entries []Entry `json:"entries,omitempty"`
	Next    string  `json:"next,omitempty"`
	FD      bool    `json:"fd,omitempty"`
}

// Entry is one directory row (the File Explorer's shape, minus MIME detection which stays in the daemon).
// Regular is the lstat answer the daemon's own editor path uses to refuse a device or a FIFO: without it the two paths
// would disagree about what may be opened as text.
type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Link    bool   `json:"link"`
	Regular bool   `json:"regular"`

	Size int64  `json:"size"`
	Mode string `json:"mode"`
	// Perm is the permission bits of the lstat answer. The ZIP writer uses it so an archived file keeps its mode,
	// exactly as the daemon's own archive does.
	Perm       uint32    `json:"perm,omitempty"`
	ModifiedAt time.Time `json:"modifiedAt"`
}

// Error is a refusal from the worker: Code is stable, Message is for the daemon log and the problem document.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return "fsworker: " + e.Message }

// WriteFrame writes one length-prefixed JSON frame (4-byte big-endian length, then the payload).
func WriteFrame(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(b) > MaxFrame {
		return fmt.Errorf("fsworker: frame of %d bytes exceeds the limit", len(b))
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(b)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(b)
	return err
}

// ReadFrame reads one length-prefixed JSON frame. Unknown fields are refused so a newer daemon cannot silently drive
// an older worker with a field it ignores.
func ReadFrame(r io.Reader, v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n > MaxFrame {
		return fmt.Errorf("fsworker: frame of %d bytes exceeds the limit", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(buf))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}
