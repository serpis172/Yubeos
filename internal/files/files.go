// Package files implements the File Explorer backend (docs/modules/files.md, Phase 4). Every path is relative to a
// configured root and resolved through os.Root, so ".." and symbolic links cannot leave the root.
//
// Stage 1 of the per-user isolation design (ROADMAP Item 7) is implemented here: a root may list Linux groups, and only
// an account that is a member of one of them sees it — the API answers exactly like "unknown root" otherwise. The
// kernel still enforces the permissions of the account yubeosd runs as, so this is a visibility filter, not OS-level
// isolation: stage 2 is the per-user fsworker.
package files

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Errors returned to the API layer (mapped to problem documents).
var (
	ErrRootNotFound = errors.New("files: unknown root")
	ErrNotFound     = errors.New("files: not found")
	ErrExists       = errors.New("files: already exists")
	ErrInvalidPath  = errors.New("files: invalid path")
	ErrIsDir        = errors.New("files: is a directory")
	ErrNotDir       = errors.New("files: not a directory")
	ErrTooLarge     = errors.New("files: name too long")
	ErrArchive      = errors.New("files: unsupported archive")
	ErrReadOnly     = errors.New("files: root is read-only")
	ErrAccessDenied = errors.New("files: access denied")
)

// Level is the access a caller has on one path. The levels are cumulative: write implies read, read implies view.
type Level int

const (
	LevelNone  Level = iota
	LevelView        // the entry is visible: its name may be listed
	LevelRead        // the content may be read: download, preview, archive
	LevelWrite       // the entry may be created, renamed, replaced or deleted
)

var levelNames = map[Level]string{LevelNone: "none", LevelView: "view", LevelRead: "read", LevelWrite: "write"}

func (l Level) String() string {
	if n, ok := levelNames[l]; ok {
		return n
	}
	return "none"
}

// ParseLevel accepts the wire names used by the API and the stored rules.
func ParseLevel(s string) (Level, bool) {
	for l, n := range levelNames {
		if n == s {
			return l, true
		}
	}
	return LevelNone, false
}

func (l Level) MarshalJSON() ([]byte, error) { return json.Marshal(l.String()) }

func (l *Level) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	parsed, ok := ParseLevel(s)
	if !ok {
		return fmt.Errorf("files: unknown access level %q", s)
	}
	*l = parsed
	return nil
}

// MaxNameBytes is the Linux NAME_MAX; longer names are refused before the filesystem returns ENAMETOOLONG.
const MaxNameBytes = 255

// Spec is one configured root. Groups empty means "visible to every signed-in user", which is what the plain-string
// configuration form has always meant; ReadOnly refuses every mutating operation on the root.
type Spec struct {
	Path     string
	Label    string
	Groups   []string
	ReadOnly bool
}

// Root is one visible top-level directory. The groups that gate it are deliberately not exposed: the API must neither
// confirm a root the caller cannot see nor name the group that would unlock it.
type Root struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly"`
	// Level is the caller's access on the root itself (docs/modules/access.md). mode: ro still refuses writes whatever
	// it says, and a caller may see a root only because a folder below it is shared with them.
	Level Level `json:"level"`
}

// Access is the caller whose roots are served. Visibility comes from the Linux account's groups, so the File Explorer
// and the SMB/NFS shares describe the same "who" (docs/modules/files.md §3). Admin is the Yubeos administrator role,
// which sees every configured root: the owner of the machine must never be locked out of its own data by a group name
// that does not exist. A read-only root stays read-only for an admin too.
type Access struct {
	User  string
	Admin bool
	// LinuxUser is the Linux account behind a Yubeos account: the roots listed in files.roots are matched by its groups.
	// Empty means there is none (a Yubeos-only account), so only the Yubeos rules can grant access.
	LinuxUser string
}

// linuxName is the Linux account whose groups decide the unmanaged roots. A Yubeos-only account has none: the account
// name is not looked up in /etc/group, so such an account sees only the roots a Yubeos rule grants.
func (a Access) linuxName() string { return a.LinuxUser }

// GroupLookup resolves the Linux groups of an account (tests inject a fake; production reads /etc/group).
type GroupLookup func(username string) ([]string, error)

// Authorizer resolves the Yubeos access model (internal/access) for a caller. managed is false when no rule names the
// caller for the root: the configured files.roots groups then decide, so an installation that never used the Access
// page keeps working. path is the level on rel, visible the best level the caller has in the subtree at rel (it
// decides whether a folder appears at all); a failure to resolve must be reported as managed with no level.
type Authorizer interface {
	Levels(user, rootPath, rel string) (path, visible Level, managed bool)
}

type rootEntry struct {
	Root
	groups []string
}

// Entry is one directory row.
type Entry struct {
	Name       string    `json:"name"`
	Path       string    `json:"path"` // relative to the root
	Dir        bool      `json:"dir"`
	Link       bool      `json:"link"`
	Size       int64     `json:"size"`
	Mode       string    `json:"mode"`
	ModifiedAt time.Time `json:"modifiedAt"`
	MIME       string    `json:"mime,omitempty"`
}

// ListResult is a page of a directory.
type ListResult struct {
	Root    Root    `json:"root"`
	Path    string  `json:"path"`
	Entries []Entry `json:"entries"`
	// Next is the name to pass as `after` for the next page ("" when this is the last page).
	Next string `json:"next,omitempty"`
}

// Service serves the roots the requesting account may see.
type Service struct {
	roots  []rootEntry
	follow bool
	lookup GroupLookup
	authz  Authorizer
	// worker, when set, runs the operations as the caller's Linux account (worker.go, ADR-0015 stage 3).
	worker Factory

	mu    sync.Mutex
	cache map[string]cachedGroups
}

type cachedGroups struct {
	names []string
	at    time.Time
}

// groupsTTL bounds how long one Linux group lookup is reused: membership changes rarely and every request would
// otherwise read /etc/passwd and /etc/group.
const groupsTTL = 30 * time.Second

// New builds a Service from absolute root paths visible to every signed-in user (the plain-string configuration form).
func New(rootPaths []string, followSymlinks bool) *Service {
	specs := make([]Spec, 0, len(rootPaths))
	for _, p := range rootPaths {
		specs = append(specs, Spec{Path: p})
	}
	return NewSpecs(specs, followSymlinks)
}

// NewSpecs builds a Service from configured roots. IDs are stable for a given configuration order (r1, r2, …) and are
// assigned before any visibility filter, so an ID never changes when the caller's groups do.
func NewSpecs(specs []Spec, followSymlinks bool) *Service {
	s := &Service{follow: followSymlinks, cache: map[string]cachedGroups{}}
	seen := map[string]bool{}
	for _, spec := range specs {
		clean := filepath.Clean(spec.Path)
		if !filepath.IsAbs(clean) || clean == "/" || seen[clean] {
			continue
		}
		seen[clean] = true
		label := strings.TrimSpace(spec.Label)
		if label == "" {
			label = filepath.Base(clean)
			if label == "." || label == string(filepath.Separator) || label == "" {
				label = clean
			}
		}
		s.roots = append(s.roots, rootEntry{
			Root:   Root{ID: "r" + strconv.Itoa(len(s.roots)+1), Label: label, Path: clean, ReadOnly: spec.ReadOnly},
			groups: normalizeGroups(spec.Groups),
		})
	}
	return s
}

// WithGroupLookup replaces the Linux group resolver (tests, or a caller that already read /etc/group).
func (s *Service) WithGroupLookup(fn GroupLookup) *Service {
	s.lookup = fn
	return s
}

// WithAuthorizer installs the Yubeos access model (internal/access). Nil keeps the files.roots groups only.
func (s *Service) WithAuthorizer(a Authorizer) *Service {
	s.authz = a
	return s
}

// levelsAt is the one place that combines the administrator role, the Yubeos rules and the configured Linux groups.
// path is the access on rel, visible the best access in the subtree rooted at rel (a folder appears when anything in
// it is shared), and both are LevelNone when the caller may not see that part of the tree at all.
func (s *Service) levelsAt(acc Access, r rootEntry, rel string) (path, visible Level) {
	if acc.Admin {
		return LevelWrite, LevelWrite
	}
	if s.authz != nil {
		if p, v, managed := s.authz.Levels(acc.User, r.Path, rel); managed {
			return p, v
		}
	}
	if name := acc.linuxName(); name != "" && visibleTo(r, s.groupsOf(name)) {
		return LevelWrite, LevelWrite
	}
	return LevelNone, LevelNone
}

// rootView is the caller's view of a configured root, with the access level on the root itself (a caller may see the
// root only because a folder below it is shared, and then has no level at the root).
func (s *Service) rootView(acc Access, r rootEntry) Root {
	root := r.Root
	root.Level, _ = s.levelsAt(acc, r, "")
	return root
}

func normalizeGroups(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, g := range in {
		if g = strings.TrimSpace(g); g != "" && !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	return out
}

// Configured reports whether at least one root is configured (the API answers 503 otherwise).
func (s *Service) Configured() bool { return s != nil && len(s.roots) > 0 }

// Roots lists the roots acc may see. A root without groups is visible to every signed-in user; an administrator
// (acc.Admin) sees every root, whatever its groups.
func (s *Service) Roots(acc Access) []Root {
	out := make([]Root, 0, len(s.roots))
	for _, r := range s.roots {
		if _, visible := s.levelsAt(acc, r, ""); visible >= LevelView {
			out = append(out, s.rootView(acc, r))
		}
	}
	return out
}

func visibleTo(r rootEntry, groups map[string]bool) bool {
	if len(r.groups) == 0 {
		return true
	}
	for _, g := range r.groups {
		if groups[g] {
			return true
		}
	}
	return false
}

// groupsOf returns the caller's Linux groups, cached for groupsTTL. An unknown account or a failed lookup yields no
// groups: only the roots visible to everyone stay reachable, which fails closed.
func (s *Service) groupsOf(user string) map[string]bool {
	out := map[string]bool{}
	if user == "" {
		return out
	}
	now := time.Now()
	s.mu.Lock()
	entry, ok := s.cache[user]
	s.mu.Unlock()
	if !ok || now.Sub(entry.at) > groupsTTL {
		names, err := s.resolveGroups(user)
		if err != nil {
			names = nil
		}
		entry = cachedGroups{names: names, at: now}
		s.mu.Lock()
		s.cache[user] = entry
		s.mu.Unlock()
	}
	for _, g := range entry.names {
		out[g] = true
	}
	return out
}

func (s *Service) resolveGroups(user string) ([]string, error) {
	if s.lookup != nil {
		return s.lookup(user)
	}
	return LinuxGroups(user)
}

// LinuxGroups returns the group names of a Linux account. os/user reads /etc/passwd and /etc/group (no cgo, no NSS
// plugins), the same resolution identity.Linux uses.
func LinuxGroups(username string) ([]string, error) {
	u, err := user.Lookup(username)
	if err != nil {
		return nil, err
	}
	gids, err := u.GroupIds()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(gids))
	for _, gid := range gids {
		g, err := user.LookupGroupId(gid)
		if err != nil {
			continue
		}
		out = append(out, g.Name)
	}
	return out, nil
}

func (s *Service) root(acc Access, id string) (rootEntry, error) {
	for _, r := range s.roots {
		if r.ID != id {
			continue
		}
		if _, visible := s.levelsAt(acc, r, ""); visible >= LevelView {
			return r, nil
		}
		break
	}
	// A root the caller cannot see answers exactly like one that does not exist: no existence oracle.
	return rootEntry{}, ErrRootNotFound
}

// open resolves rootID for acc and returns the os.Root plus the cleaned relative path and the caller's level on it.
// need is the level the operation requires: a folder the caller may not see answers like a missing one, and a write
// the caller may not perform is refused with ErrAccessDenied rather than pretending the path is absent.
func (s *Service) open(acc Access, rootID, rel string, need Level) (*os.Root, string, rootEntry, Level, error) {
	clean, r, level, err := s.policy(acc, rootID, rel, need)
	if err != nil {
		return nil, "", rootEntry{}, LevelNone, err
	}
	or, err := os.OpenRoot(r.Path)
	if err != nil {
		return nil, "", rootEntry{}, LevelNone, fmt.Errorf("%w: %v", ErrNotFound, err)
	}
	return or, clean, r, level, nil
}

// cleanRel turns a cleaned path into the rule-relative form (the root itself is "").
func cleanRel(clean string) string {
	if clean == "." {
		return ""
	}
	return clean
}

// CleanPath normalises a client-supplied path. It refuses NUL bytes and ".." segments; a leading slash is accepted
// and treated as the root, so URLs and JSON can both use absolute-looking paths.
func CleanPath(p string) (string, error) {
	if strings.ContainsRune(p, 0) {
		return "", ErrInvalidPath
	}
	if len(p) > 4096 {
		return "", ErrInvalidPath
	}
	p = strings.ReplaceAll(p, "\\", "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", ErrInvalidPath
		}
	}
	clean := strings.TrimPrefix(path.Clean("/"+p), "/")
	if clean == "" {
		return ".", nil
	}
	return clean, nil
}

// ValidateName checks a single new file/folder name.
func ValidateName(name string) error {
	switch {
	case name == "", name == ".", name == "..":
		return ErrInvalidPath
	case strings.ContainsAny(name, "/\x00"):
		return ErrInvalidPath
	case len(name) > MaxNameBytes:
		return ErrTooLarge
	}
	return nil
}

// List returns one page of dir (sorted by name, folders are not separated: the UI sorts).
func (s *Service) List(ctx context.Context, acc Access, rootID, dir string, limit int, after, sortBy string) (ListResult, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return ListResult{}, err
	} else if sess != nil {
		return s.listWorker(ctx, sess, acc, rootID, dir, limit, after, sortBy)
	}
	or, clean, root, level, err := s.open(acc, rootID, dir, LevelNone)
	if err != nil {
		return ListResult{}, err
	}
	defer or.Close()
	f, err := or.Open(clean)
	if err != nil {
		return ListResult{}, mapErr(err)
	}
	defer f.Close()
	des, err := f.ReadDir(-1)
	if err != nil {
		return ListResult{}, mapErr(err)
	}
	entries := make([]Entry, 0, len(des))
	base := ""
	baseRel := cleanRel(clean)
	if clean != "." {
		base = clean + "/"
	}
	for _, de := range des {
		info, ierr := de.Info()
		if ierr != nil { // vanished between readdir and stat: skip rather than fail the whole page
			continue
		}
		// A folder the caller may not see is not listed at all: the listing is the access model's only surface.
		entryRel := de.Name()
		if baseRel != "" {
			entryRel = baseRel + "/" + de.Name()
		}
		if _, visible := s.levelsAt(acc, root, entryRel); visible < LevelView {
			continue
		}
		e := Entry{Name: de.Name(), Path: base + de.Name(), Dir: info.IsDir(), Link: info.Mode()&fs.ModeSymlink != 0,
			Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime()}
		if !e.Dir && !e.Link {
			e.MIME = mimeOf(e.Name)
		}
		entries = append(entries, e)
	}
	sortEntries(entries, sortBy)
	if after != "" {
		entries = entries[afterIndex(entries, after, sortBy):]
	}
	root.Root.Level = level
	res := ListResult{Root: root.Root, Path: clean, Entries: entries}
	if limit <= 0 || limit > 2000 {
		limit = 500
	}
	if len(entries) > limit {
		res.Entries = entries[:limit]
		res.Next = res.Entries[len(res.Entries)-1].Name
	}
	return res, nil
}

// nameLess is the display order of names: case-insensitive, with the raw name as a tie-break so the order is total
// and identical on every request (pagination depends on that).
func nameLess(a, b string) bool {
	if la, lb := strings.ToLower(a), strings.ToLower(b); la != lb {
		return la < lb
	}
	return a < b
}

func sortEntries(entries []Entry, by string) {
	less := func(i, j int) bool { return nameLess(entries[i].Name, entries[j].Name) }
	switch by {
	case "size":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if a.Size != b.Size {
				return a.Size > b.Size
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	case "date":
		less = func(i, j int) bool {
			if a, b := entries[i], entries[j]; a.Dir != b.Dir {
				return a.Dir
			} else if !a.ModifiedAt.Equal(b.ModifiedAt) {
				return a.ModifiedAt.After(b.ModifiedAt)
			}
			return nameLess(entries[i].Name, entries[j].Name)
		}
	}
	sort.SliceStable(entries, less)
}

// afterIndex returns the index of the first entry that follows the cursor `after` (the last name of the previous
// page) in the already sorted list. If that entry vanished meanwhile, name order still gives an exact answer; for
// the other orders the page restarts from the top rather than skipping entries.
func afterIndex(entries []Entry, after, by string) int {
	for i, e := range entries {
		if e.Name == after {
			return i + 1
		}
	}
	if by == "" || by == "name" {
		return sort.Search(len(entries), func(i int) bool { return nameLess(after, entries[i].Name) })
	}
	return 0
}

// Stat describes one path.
func (s *Service) Stat(ctx context.Context, acc Access, rootID, p string) (Entry, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return Entry{}, err
	} else if sess != nil {
		return s.statWorker(ctx, sess, acc, rootID, p)
	}
	or, clean, _, _, err := s.open(acc, rootID, p, LevelRead)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	info, err := or.Lstat(clean)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	e := Entry{Name: path.Base(strings.TrimSuffix(clean, "/")), Path: clean, Dir: info.IsDir(),
		Link: info.Mode()&fs.ModeSymlink != 0, Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime()}
	if !e.Dir && !e.Link {
		e.MIME = mimeOf(e.Name)
	}
	return e, nil
}

// OpenFile opens a file for download (Range requests are handled by the HTTP layer).
func (s *Service) OpenFile(ctx context.Context, acc Access, rootID, p string) (*os.File, fs.FileInfo, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return nil, nil, err
	} else if sess != nil {
		f, _, err := s.openWorker(ctx, sess, acc, rootID, p)
		if err != nil {
			return nil, nil, err
		}
		info, err := f.Stat()
		if err != nil {
			f.Close()
			return nil, nil, mapErr(err)
		}
		return f, info, nil
	}
	or, clean, _, _, err := s.open(acc, rootID, p, LevelRead)
	if err != nil {
		return nil, nil, err
	}
	f, err := or.Open(clean)
	if err != nil {
		or.Close()
		return nil, nil, mapErr(err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		or.Close()
		return nil, nil, mapErr(err)
	}
	if info.IsDir() {
		f.Close()
		or.Close()
		return nil, nil, ErrIsDir
	}
	or.Close() // the open file descriptor is independent of the root handle
	return f, info, nil
}

// Upload streams r into dir/name atomically: a hidden temporary file in the same directory is fsynced and renamed,
// so a killed upload never leaves a visible partial file.
func (s *Service) Upload(ctx context.Context, acc Access, rootID, dir, name string, r io.Reader, overwrite bool) (Entry, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return Entry{}, err
	} else if sess != nil {
		return s.uploadWorker(ctx, sess, acc, rootID, dir, name, r, overwrite)
	}
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	or, cleanDir, root, _, err := s.open(acc, rootID, dir, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	if root.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	target := name
	if cleanDir != "." {
		target = cleanDir + "/" + name
	}
	if _, err := or.Lstat(target); err == nil && !overwrite {
		return Entry{}, ErrExists
	}
	if _, err := or.Lstat(cleanDir); err != nil {
		return Entry{}, mapErr(err)
	}
	tmpName := cleanDir + "/.yubeos-upload-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	tmp, err := or.OpenFile(tmpName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			_ = or.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, r); err != nil {
		return Entry{}, err
	}
	if err := tmp.Sync(); err != nil {
		return Entry{}, err
	}
	if err := tmp.Close(); err != nil {
		return Entry{}, err
	}
	if err := or.Rename(tmpName, target); err != nil {
		return Entry{}, mapErr(err)
	}
	ok = true
	info, err := or.Lstat(target)
	if err != nil {
		return Entry{}, mapErr(err)
	}
	return Entry{Name: name, Path: target, Size: info.Size(), Mode: info.Mode().String(), ModifiedAt: info.ModTime(),
		Dir: false, MIME: mimeOf(name)}, nil
}

// Mkdir creates a folder.
func (s *Service) Mkdir(ctx context.Context, acc Access, rootID, dir, name string) (Entry, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return Entry{}, err
	} else if sess != nil {
		return s.mkdirWorker(ctx, sess, acc, rootID, dir, name)
	}
	if err := ValidateName(name); err != nil {
		return Entry{}, err
	}
	or, cleanDir, root, _, err := s.open(acc, rootID, dir, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	if root.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	target := name
	if cleanDir != "." {
		target = cleanDir + "/" + name
	}
	if err := or.Mkdir(target, 0o755); err != nil {
		return Entry{}, mapErr(err)
	}
	return Entry{Name: name, Path: target, Dir: true, ModifiedAt: time.Now()}, nil
}

// Rename renames a file or folder inside its directory (cross-directory moves are Phase 4 v1.1).
func (s *Service) Rename(ctx context.Context, acc Access, rootID, p, newName string) (Entry, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return Entry{}, err
	} else if sess != nil {
		return s.renameWorker(ctx, sess, acc, rootID, p, newName)
	}
	if err := ValidateName(newName); err != nil {
		return Entry{}, err
	}
	or, clean, root, _, err := s.open(acc, rootID, p, LevelWrite)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	if root.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	if clean == "." {
		return Entry{}, ErrInvalidPath
	}
	target := path.Join(path.Dir(clean), newName)
	if target == clean {
		return s.Stat(ctx, acc, rootID, clean)
	}
	if err := or.Rename(clean, target); err != nil {
		return Entry{}, mapErr(err)
	}
	return s.Stat(ctx, acc, rootID, target)
}

// Delete removes a file, a symlink or an empty folder. recursive also removes a non-empty folder tree.
func (s *Service) Delete(ctx context.Context, acc Access, rootID, p string, recursive bool) error {
	if sess, err := s.session(ctx, acc); err != nil {
		return err
	} else if sess != nil {
		return s.deleteWorker(ctx, sess, acc, rootID, p, recursive)
	}
	or, clean, root, _, err := s.open(acc, rootID, p, LevelWrite)
	if err != nil {
		return err
	}
	defer or.Close()
	if root.ReadOnly {
		return ErrReadOnly
	}
	if clean == "." {
		return ErrInvalidPath // never delete the root itself
	}
	info, err := or.Lstat(clean)
	if err != nil {
		return mapErr(err)
	}
	if info.IsDir() && recursive {
		return mapErr(or.RemoveAll(clean))
	}
	return mapErr(or.Remove(clean))
}

// Archive writes a ZIP of the selected paths to w. It streams (constant memory) and never follows selected symlinks.
// With a worker, the daemon asks it for the shape (stat, list) and the bytes (open) of every member, so the ZIP is read
// as the caller's account and the daemon never opens a user file itself. Without one, the read stays in-process, which
// the packaged daemon is allowed to do without a ReadWritePaths= entry. The context stops the stream when the browser
// goes away.
func (s *Service) Archive(ctx context.Context, acc Access, rootID string, paths []string, w io.Writer) error {
	if sess, err := s.session(ctx, acc); err != nil {
		return err
	} else if sess != nil {
		return s.archiveWorker(ctx, sess, acc, rootID, paths, w)
	}
	or, _, root, _, err := s.open(acc, rootID, ".", LevelNone)
	if err != nil {
		return err
	}
	defer or.Close()
	zw := zip.NewWriter(w)
	for _, p := range paths {
		if err := ctxOr(ctx).Err(); err != nil {
			return err
		}
		clean, err := CleanPath(p)
		if err != nil {
			return err
		}
		if clean == "." {
			continue
		}
		if level, _ := s.levelsAt(acc, root, clean); level < LevelRead {
			continue // not shared with the caller at a readable level: leave it out silently
		}
		info, err := or.Lstat(clean)
		if err != nil {
			continue // vanished: skip instead of failing the whole archive
		}
		if err := addToZip(zw, or, clean, info); err != nil {
			_ = zw.Close()
			return err
		}
	}
	return zw.Close()
}

func addToZip(zw *zip.Writer, or *os.Root, clean string, info fs.FileInfo) error {
	if info.IsDir() {
		des, err := readDir(or, clean)
		if err != nil {
			return err
		}
		hdr := &zip.FileHeader{Name: clean + "/", Method: zip.Store, Modified: info.ModTime()}
		if _, err := zw.CreateHeader(hdr); err != nil {
			return err
		}
		for _, de := range des {
			childInfo, err := de.Info()
			if err != nil {
				continue
			}
			if err := addToZip(zw, or, clean+"/"+de.Name(), childInfo); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() {
		return nil // sockets, FIFOs, devices and symlinks are not archived
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = clean
	hdr.Method = zip.Deflate
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := or.Open(clean)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // vanished between the stat and the open: skip it, do not fail the archive
		}
		return err
	}
	defer f.Close()
	_, err = io.Copy(out, f)
	return err
}

// Bounds for one extraction: a ZIP bomb is refused before the disk fills, and the limits are generous enough for an
// ordinary photo or document archive.
const (
	MaxExtractEntries = 100_000
	MaxExtractBytes   = 64 << 30
)

// ExtractZip unpacks a .zip that already lives in the root into destDir (also inside the root). Every member is
// resolved with CleanPath, so an absolute name or a ".." segment is refused before anything is written (zip-slip).
// Directories are created, symlinks and devices are skipped, and the write budget bounds a decompression bomb.
func (s *Service) ExtractZip(ctx context.Context, acc Access, rootID, archivePath, destDir string, overwrite bool) (Entry, error) {
	if sess, err := s.session(ctx, acc); err != nil {
		return Entry{}, err
	} else if sess != nil {
		return s.extractWorker(ctx, sess, acc, rootID, archivePath, destDir, overwrite)
	}
	or, _, root, _, err := s.open(acc, rootID, ".", LevelNone)
	if err != nil {
		return Entry{}, err
	}
	defer or.Close()
	if root.ReadOnly {
		return Entry{}, ErrReadOnly
	}
	cleanArchive, err := CleanPath(archivePath)
	if err != nil {
		return Entry{}, err
	}
	if cleanArchive == "." {
		return Entry{}, ErrIsDir
	}
	if level, _ := s.levelsAt(acc, root, cleanArchive); level < LevelRead {
		return Entry{}, ErrNotFound
	}
	cleanDest, err := CleanPath(destDir)
	if err != nil {
		return Entry{}, err
	}
	if level, _ := s.levelsAt(acc, root, cleanRel(cleanDest)); level < LevelWrite {
		return Entry{}, ErrAccessDenied
	}
	f, err := or.Open(cleanArchive)
	if err != nil {
		return Entry{}, extractErr("open archive", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Entry{}, extractErr("stat archive", err)
	}
	if info.IsDir() {
		return Entry{}, ErrIsDir
	}
	zr, err := zip.NewReader(f, info.Size())
	if err != nil {
		return Entry{}, fmt.Errorf("%w: %v", ErrArchive, err)
	}
	if len(zr.File) > MaxExtractEntries {
		return Entry{}, fmt.Errorf("%w: archive has more than %d entries", ErrTooLarge, MaxExtractEntries)
	}
	if err := or.MkdirAll(cleanDest, 0o755); err != nil {
		return Entry{}, extractErr("create destination", err)
	}
	var written int64
	for _, zf := range zr.File {
		rel, err := CleanPath(zf.Name)
		if err != nil {
			return Entry{}, fmt.Errorf("%w: unsafe archive member %q", ErrInvalidPath, zf.Name)
		}
		if rel == "." {
			continue
		}
		target := path.Join(cleanDest, rel)
		if zf.FileInfo().IsDir() {
			if err := or.MkdirAll(target, 0o755); err != nil {
				return Entry{}, mapErr(err)
			}
			continue
		}
		if !zf.Mode().IsRegular() {
			continue // symlinks, devices and FIFOs are never extracted
		}
		if err := or.MkdirAll(path.Dir(target), 0o755); err != nil {
			return Entry{}, extractErr("create parent folder", err)
		}
		flags := os.O_CREATE | os.O_WRONLY
		if overwrite {
			flags |= os.O_TRUNC
		} else {
			flags |= os.O_EXCL
		}
		out, err := or.OpenFile(target, flags, 0o644)
		if err != nil {
			return Entry{}, extractErr("create file", err)
		}
		rc, err := zf.Open()
		if err != nil {
			out.Close()
			return Entry{}, fmt.Errorf("%w: %v", ErrArchive, err)
		}
		remain := int64(MaxExtractBytes) - written
		n, cerr := io.Copy(out, io.LimitReader(rc, remain+1))
		rc.Close()
		written += n
		if cerr == nil {
			cerr = out.Sync()
		}
		if err := out.Close(); cerr == nil {
			cerr = err
		}
		if cerr != nil {
			_ = or.Remove(target)
			return Entry{}, cerr
		}
		if n > remain {
			_ = or.Remove(target)
			return Entry{}, fmt.Errorf("%w: archive expands past %d bytes", ErrTooLarge, int64(MaxExtractBytes))
		}
	}
	return Entry{Name: path.Base(cleanDest), Path: cleanDest, Dir: true, ModifiedAt: time.Now()}, nil
}

// extractErr keeps the mapped error (errors.Is still works for the API) and adds the step that failed.
func extractErr(step string, err error) error {
	return fmt.Errorf("extract: %s: %w", step, mapErr(err))
}

func readDir(or *os.Root, clean string) ([]fs.DirEntry, error) {
	f, err := or.Open(clean)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func mapErr(err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ErrNotFound
	case errors.Is(err, fs.ErrExist):
		return ErrExists
	case errors.Is(err, fs.ErrPermission):
		return fs.ErrPermission
	case errors.Is(err, fs.ErrInvalid):
		return ErrInvalidPath
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		msg := pe.Err.Error()
		switch {
		case strings.Contains(msg, "not a directory"):
			return ErrNotDir
		case strings.Contains(msg, "is a directory"):
			return ErrIsDir
		case strings.Contains(msg, "invalid argument"), strings.Contains(msg, "no such file"):
			if strings.Contains(msg, "no such file") {
				return ErrNotFound
			}
			return ErrInvalidPath
		}
	}
	return err
}

var mimeTypes = map[string]string{
	".txt": "text/plain", ".md": "text/markdown", ".json": "application/json", ".yaml": "application/yaml",
	".yml": "application/yaml", ".pdf": "application/pdf", ".png": "image/png", ".jpg": "image/jpeg",
	".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
	".mp4": "video/mp4", ".mkv": "video/x-matroska", ".mp3": "audio/mpeg", ".flac": "audio/flac",
	".zip": "application/zip", ".gz": "application/gzip", ".tar": "application/x-tar", ".iso": "application/x-iso9660-image",
	".csv": "text/csv", ".log": "text/plain", ".go": "text/plain", ".ts": "text/plain", ".tsx": "text/plain",
}

func mimeOf(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if m, ok := mimeTypes[ext]; ok {
		return m
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

// Demo seeds a temporary root with deterministic content so --demo shows a real file tree.
func Demo(dir string) (*Service, error) {
	files := map[string]string{
		"Media/Films/readme.txt":            "Sample film folder.\n",
		"Media/Music/playlist.m3u":          "#EXTM3U\n",
		"Documents/notes.md":                "# Notes\n\nDemo content for the File Explorer.\n",
		"Documents/archive/2025/report.csv": "month,total\njan,42\n",
		"Backups/config.json":               "{\"demo\": true}\n",
	}
	for name, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			return nil, err
		}
	}
	return New([]string{dir}, false), nil
}
