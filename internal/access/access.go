// Package access stores the Yubeos-native access model: groups of Yubeos users and inherited permission rules on file
// roots and folders (docs/modules/access.md). Rules are keyed by the configured root path and a folder path relative to
// it, so they survive a configuration reorder; the empty path means the whole root. A rule applies to everything below
// its folder, and the most specific (or highest) rule wins.
//
// The policy fails closed: a root that has rules is governed by them alone, and a caller without a matching rule sees
// nothing — not even the listing. A root with no rules keeps the historical behaviour (files.roots `groups`), so an
// installation that never opens the Access page behaves exactly as before.
package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/serpis172/Yubeos/internal/files"
)

// Errors returned to the API layer.
var (
	ErrInvalid  = errors.New("access: invalid input")
	ErrNotFound = errors.New("access: not found")
	ErrConflict = errors.New("access: already exists")
)

// Subject kinds of a rule.
const (
	SubjectUser  = "user"
	SubjectGroup = "group"
)

// Modules are the panels an administrator may switch off for an account or a group. The names match the navigation
// ids and the route prefixes mapped in internal/api (moduleForPath).
var Modules = []string{"dashboard", "files", "disks", "sharing", "terminal", "vms", "addons", "repopapers", "security", "access"}

// DefaultModules is what a non-administrator may use when nothing is denied: every panel except the two that also need
// the administrator role.
func DefaultModules() []string {
	out := make([]string, 0, len(Modules))
	for _, m := range Modules {
		if m != "security" && m != "access" {
			out = append(out, m)
		}
	}
	return out
}

// ValidModule reports whether m is a module an administrator can deny.
func ValidModule(m string) bool {
	for _, known := range Modules {
		if known == m {
			return true
		}
	}
	return false
}

// tagModules maps the built-in tags to the module they switch off. A tag is matched case-insensitively; other tags are
// stored and shown but change nothing.
var tagModules = map[string]string{
	"nodashboard": "dashboard", "nofiles": "files", "nodisks": "disks", "nosharing": "sharing",
	"noterminal": "terminal", "novm": "vms", "novms": "vms", "noaddons": "addons",
	"norepopapers": "repopapers", "nosecurity": "security", "noaccess": "access",
}

var tagPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:_-]{0,31}$`)

// Denial removes one module from a subject's default set.
type Denial struct {
	SubjectKind string `json:"subjectKind"`
	Subject     string `json:"subject"`
	Module      string `json:"module"`
}

// SubjectTags is the free-form tag list of one subject.
type SubjectTags struct {
	SubjectKind string   `json:"subjectKind"`
	Subject     string   `json:"subject"`
	Tags        []string `json:"tags"`
}

// ModuleSet is what one account may use, plus its own tags.
type ModuleSet struct {
	Allowed []string `json:"allowed"`
	Tags    []string `json:"tags"`
}

var (
	groupName = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,31}$`)
	userName  = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
)

// Group is a named set of Yubeos accounts.
type Group struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Members     []string `json:"members"`
}

// Rule grants one subject a level on a root and everything below one folder in it.
type Rule struct {
	ID          int64       `json:"id"`
	Root        string      `json:"root"` // absolute configured root path
	Path        string      `json:"path"` // "" = the whole root, otherwise a clean relative folder path
	SubjectKind string      `json:"subjectKind"`
	Subject     string      `json:"subject"`
	Level       files.Level `json:"level"`
}

// User is an account shown in the Access page (read-only view of users_meta).
type User struct {
	Username string   `json:"username"`
	Role     string   `json:"role"`
	Enabled  bool     `json:"enabled"`
	Groups   []string `json:"groups"`
}

// validateSubject checks the subject kind and name, and that a group exists when the subject is a group.
func (s Store) validateSubject(ctx context.Context, kind, subject string) error {
	switch kind {
	case SubjectUser:
		if !userName.MatchString(subject) {
			return fmt.Errorf("%w: invalid user name", ErrInvalid)
		}
		return nil
	case SubjectGroup:
		if !groupName.MatchString(subject) {
			return fmt.Errorf("%w: invalid group name", ErrInvalid)
		}
		var one int
		if err := s.DB.QueryRowContext(ctx, `SELECT 1 FROM access_groups WHERE name=?`, subject).Scan(&one); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: group %q does not exist", ErrNotFound, subject)
			}
			return err
		}
		return nil
	default:
		return fmt.Errorf("%w: subjectKind must be %q or %q", ErrInvalid, SubjectUser, SubjectGroup)
	}
}

// Denials lists every module denial.
func (s Store) Denials(ctx context.Context) ([]Denial, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT subject_kind, subject, module FROM access_denials ORDER BY subject_kind, subject, module`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Denial{}
	for rows.Next() {
		var d Denial
		if err := rows.Scan(&d.SubjectKind, &d.Subject, &d.Module); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDenials replaces the modules a subject may not use. An empty list clears the subject's denials.
func (s Store) SetDenials(ctx context.Context, kind, subject string, modules []string) error {
	if err := s.validateSubject(ctx, kind, subject); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, m := range modules {
		if !ValidModule(m) {
			return fmt.Errorf("%w: unknown module %q", ErrInvalid, m)
		}
		if seen[m] {
			return fmt.Errorf("%w: module %q listed twice", ErrInvalid, m)
		}
		seen[m] = true
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM access_denials WHERE subject_kind=? AND subject=?`, kind, subject); err != nil {
			return err
		}
		for _, m := range modules {
			if _, err := tx.ExecContext(ctx, `INSERT INTO access_denials(subject_kind, subject, module) VALUES(?,?,?)`, kind, subject, m); err != nil {
				return err
			}
		}
		return nil
	})
}

// Tags lists the tags of every subject that has any.
func (s Store) Tags(ctx context.Context) ([]SubjectTags, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT subject_kind, subject, tag FROM access_tags ORDER BY subject_kind, subject, tag`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SubjectTags{}
	index := map[string]int{}
	for rows.Next() {
		var kind, subject, tag string
		if err := rows.Scan(&kind, &subject, &tag); err != nil {
			return nil, err
		}
		key := kind + ":" + subject
		if i, ok := index[key]; ok {
			out[i].Tags = append(out[i].Tags, tag)
			continue
		}
		index[key] = len(out)
		out = append(out, SubjectTags{SubjectKind: kind, Subject: subject, Tags: []string{tag}})
	}
	return out, rows.Err()
}

// SetTags replaces the tags of one subject.
func (s Store) SetTags(ctx context.Context, kind, subject string, tags []string) error {
	if err := s.validateSubject(ctx, kind, subject); err != nil {
		return err
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(tags))
	for _, tg := range tags {
		tg = strings.TrimSpace(tg)
		if tg == "" || seen[strings.ToLower(tg)] {
			continue
		}
		if !tagPattern.MatchString(tg) {
			return fmt.Errorf("%w: tag %q must be 1..32 characters, starting with a letter (letters, digits, ':', '-', '_')", ErrInvalid, tg)
		}
		if len(clean) >= 16 {
			return fmt.Errorf("%w: at most 16 tags per subject", ErrInvalid)
		}
		seen[strings.ToLower(tg)] = true
		clean = append(clean, tg)
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM access_tags WHERE subject_kind=? AND subject=?`, kind, subject); err != nil {
			return err
		}
		for _, tg := range clean {
			if _, err := tx.ExecContext(ctx, `INSERT INTO access_tags(subject_kind, subject, tag) VALUES(?,?,?)`, kind, subject, tg); err != nil {
				return err
			}
		}
		return nil
	})
}

// Store persists groups, memberships and rules in the daemon database.
type Store struct{ DB *sql.DB }

// Groups returns every group with its members, sorted by name.
func (s Store) Groups(ctx context.Context) ([]Group, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, description FROM access_groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	index := map[string]int{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.Name, &g.Description); err != nil {
			return nil, err
		}
		g.Members = []string{}
		index[g.Name] = len(out)
		out = append(out, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT group_name, username FROM access_group_members ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g, u string
		if err := rows.Scan(&g, &u); err != nil {
			return nil, err
		}
		if i, ok := index[g]; ok {
			out[i].Members = append(out[i].Members, u)
		}
	}
	return out, rows.Err()
}

// CreateGroup adds an empty group.
func (s Store) CreateGroup(ctx context.Context, name, description string) (Group, error) {
	name = strings.TrimSpace(name)
	if !groupName.MatchString(name) {
		return Group{}, fmt.Errorf("%w: a group name is 2..32 characters: lowercase letters, digits, '-' or '_', starting with a letter", ErrInvalid)
	}
	description = strings.TrimSpace(description)
	if len(description) > 200 {
		return Group{}, fmt.Errorf("%w: the description is longer than 200 characters", ErrInvalid)
	}
	res, err := s.DB.ExecContext(ctx, `INSERT INTO access_groups(name, description, created_at) VALUES(?,?,?)`, name, description, time.Now().UnixMilli())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "constraint") {
			return Group{}, fmt.Errorf("%w: group %q already exists", ErrConflict, name)
		}
		return Group{}, err
	}
	_ = res
	return Group{Name: name, Description: description, Members: []string{}}, nil
}

// DeleteGroup removes a group, its memberships and the rules that name it.
func (s Store) DeleteGroup(ctx context.Context, name string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM access_groups WHERE name=?`, name)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: group %q does not exist", ErrNotFound, name)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM access_rules WHERE subject_kind='group' AND subject=?`, name); err != nil {
			return err
		}
		return nil
	})
}

// AddMember puts a Yubeos account in a group.
func (s Store) AddMember(ctx context.Context, group, user string) error {
	if !groupName.MatchString(group) {
		return fmt.Errorf("%w: invalid group name", ErrInvalid)
	}
	if !userName.MatchString(user) {
		return fmt.Errorf("%w: invalid user name", ErrInvalid)
	}
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO access_group_members(group_name, username) VALUES(?,?)`, group, user); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil // already a member: the call is idempotent
		}
		if strings.Contains(err.Error(), "FOREIGN KEY") {
			return fmt.Errorf("%w: group %q does not exist", ErrNotFound, group)
		}
		return err
	}
	return nil
}

// RemoveMember takes a Yubeos account out of a group.
func (s Store) RemoveMember(ctx context.Context, group, user string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM access_group_members WHERE group_name=? AND username=?`, group, user)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: %q is not a member of %q", ErrNotFound, user, group)
	}
	return nil
}

// RemoveUser forgets an account: its group memberships, its denials, its tags and the rules that name it. Deleting an
// account must not leave rules that would apply again if the same name came back.
func (s Store) RemoveUser(ctx context.Context, username string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{
			`DELETE FROM access_group_members WHERE username=?`,
			`DELETE FROM access_denials WHERE subject_kind='user' AND subject=?`,
			`DELETE FROM access_tags WHERE subject_kind='user' AND subject=?`,
			`DELETE FROM access_rules WHERE subject_kind='user' AND subject=?`,
		} {
			if _, err := tx.ExecContext(ctx, q, username); err != nil {
				return err
			}
		}
		return nil
	})
}

// Rules returns every rule, ordered so the UI is stable.
func (s Store) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, root, path, subject_kind, subject, level FROM access_rules ORDER BY root, path, subject_kind, subject`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var level string
		if err := rows.Scan(&r.ID, &r.Root, &r.Path, &r.SubjectKind, &r.Subject, &level); err != nil {
			return nil, err
		}
		lvl, ok := files.ParseLevel(level)
		if !ok {
			continue // a level written by a newer binary: ignore rather than fail the page
		}
		r.Level = lvl
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRule inserts or replaces the rule for one (root, path, subject). Write implies read and view; there are no deny
// rules, so "no access" is the absence of a matching rule.
func (s Store) SetRule(ctx context.Context, r Rule) (Rule, error) {
	clean, err := NormalizeRule(r)
	if err != nil {
		return Rule{}, err
	}
	_, err = s.DB.ExecContext(ctx, `INSERT INTO access_rules(root, path, subject_kind, subject, level, created_at) VALUES(?,?,?,?,?,?)
		ON CONFLICT(root, path, subject_kind, subject) DO UPDATE SET level=excluded.level`,
		clean.Root, clean.Path, clean.SubjectKind, clean.Subject, clean.Level.String(), time.Now().UnixMilli())
	if err != nil {
		return Rule{}, err
	}
	if err := s.DB.QueryRowContext(ctx, `SELECT id FROM access_rules WHERE root=? AND path=? AND subject_kind=? AND subject=?`,
		clean.Root, clean.Path, clean.SubjectKind, clean.Subject).Scan(&clean.ID); err != nil {
		return Rule{}, err
	}
	return clean, nil
}

// DeleteRule removes one rule by id.
func (s Store) DeleteRule(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM access_rules WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%w: rule %d does not exist", ErrNotFound, id)
	}
	return nil
}

// Users lists the Yubeos accounts known to the daemon, with the Yubeos groups they are in.
func (s Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT username, role, enabled FROM users_meta ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	index := map[string]int{}
	for rows.Next() {
		var u User
		var enabled int
		if err := rows.Scan(&u.Username, &u.Role, &enabled); err != nil {
			return nil, err
		}
		u.Enabled = enabled == 1
		u.Groups = []string{}
		index[u.Username] = len(out)
		out = append(out, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = s.DB.QueryContext(ctx, `SELECT username, group_name FROM access_group_members ORDER BY group_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var u, g string
		if err := rows.Scan(&u, &g); err != nil {
			return nil, err
		}
		if i, ok := index[u]; ok {
			out[i].Groups = append(out[i].Groups, g)
		}
	}
	return out, rows.Err()
}

func (s Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// NormalizeRule validates a rule and normalises its root and path.
func NormalizeRule(r Rule) (Rule, error) {
	root := path.Clean(strings.TrimSpace(r.Root))
	if !strings.HasPrefix(root, "/") || root == "/" {
		return Rule{}, fmt.Errorf("%w: the root must be an absolute configured path", ErrInvalid)
	}
	r.Root = root
	raw := strings.TrimSpace(strings.ReplaceAll(r.Path, "\\", "/"))
	// Refuse ".." before Clean turns it into a harmless-looking path: the API must not accept the shape silently.
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return Rule{}, fmt.Errorf("%w: the folder path may not contain '..'", ErrInvalid)
		}
	}
	rel := strings.TrimPrefix(path.Clean("/"+raw), "/")
	if rel == "." {
		rel = ""
	}
	if len(rel) > 1024 {
		return Rule{}, fmt.Errorf("%w: the folder path is too long", ErrInvalid)
	}
	r.Path = rel
	switch r.SubjectKind {
	case SubjectUser:
		if !userName.MatchString(r.Subject) {
			return Rule{}, fmt.Errorf("%w: invalid user name", ErrInvalid)
		}
	case SubjectGroup:
		if !groupName.MatchString(r.Subject) {
			return Rule{}, fmt.Errorf("%w: invalid group name", ErrInvalid)
		}
	default:
		return Rule{}, fmt.Errorf("%w: subjectKind must be %q or %q", ErrInvalid, SubjectUser, SubjectGroup)
	}
	switch r.Level {
	case files.LevelView, files.LevelRead, files.LevelWrite:
	default:
		return Rule{}, fmt.Errorf("%w: level must be view, read or write", ErrInvalid)
	}
	return r, nil
}

// Decision is what the policy knows about one caller on one root.
type Decision struct {
	Path    files.Level // level on the requested path
	Visible files.Level // best level anywhere under the root: decides whether the root is listed at all
	Managed bool        // at least one rule for this root names the caller
}

// Policy resolves decisions from the stored rules, caching the whole model for ttl. The daemon is the only writer, so a
// mutation calls Invalidate; the ttl is the safety net, not the mechanism.
type Policy struct {
	Store *Store
	TTL   time.Duration

	mu   sync.Mutex
	at   time.Time
	snap *snapshot
}

type snapshot struct {
	byRoot  map[string][]Rule
	members map[string][]string        // username → group names
	denied  map[string]map[string]bool // "kind:subject" → modules
	tags    map[string][]string        // "kind:subject" → tags
}

const defaultTTL = 30 * time.Second

// Invalidate drops the cache: the next decision reloads the rules and memberships.
func (p *Policy) Invalidate() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.snap = nil
	p.mu.Unlock()
}

func (p *Policy) load(ctx context.Context, now time.Time) (*snapshot, error) {
	p.mu.Lock()
	snap, at := p.snap, p.at
	p.mu.Unlock()
	ttl := p.TTL
	if ttl <= 0 {
		ttl = defaultTTL
	}
	if snap != nil && now.Sub(at) < ttl {
		return snap, nil
	}
	rules, err := p.Store.Rules(ctx)
	if err != nil {
		return nil, err
	}
	groups, err := p.Store.Groups(ctx)
	if err != nil {
		return nil, err
	}
	denials, err := p.Store.Denials(ctx)
	if err != nil {
		return nil, err
	}
	tags, err := p.Store.Tags(ctx)
	if err != nil {
		return nil, err
	}
	next := &snapshot{byRoot: map[string][]Rule{}, members: map[string][]string{}, denied: map[string]map[string]bool{}, tags: map[string][]string{}}
	for _, r := range rules {
		next.byRoot[r.Root] = append(next.byRoot[r.Root], r)
	}
	for _, g := range groups {
		for _, u := range g.Members {
			next.members[u] = append(next.members[u], g.Name)
		}
	}
	for _, d := range denials {
		key := d.SubjectKind + ":" + d.Subject
		if next.denied[key] == nil {
			next.denied[key] = map[string]bool{}
		}
		next.denied[key][d.Module] = true
	}
	for _, st := range tags {
		next.tags[st.SubjectKind+":"+st.Subject] = st.Tags
	}
	p.mu.Lock()
	p.snap, p.at = next, now
	p.mu.Unlock()
	return next, nil
}

// Decide reports the level of user on rel inside rootPath. managed is false when the root has no rules at all: the
// caller then falls back to the configured Linux groups (files.roots) instead of being denied.
func (p *Policy) Decide(ctx context.Context, user, rootPath, rel string) (Decision, error) {
	if p == nil || p.Store == nil {
		return Decision{}, nil
	}
	snap, err := p.load(ctx, time.Now())
	if err != nil {
		return Decision{}, err // the caller fails closed
	}
	rules := snap.byRoot[path.Clean(rootPath)]
	if len(rules) == 0 {
		return Decision{}, nil
	}
	groups := map[string]bool{}
	for _, g := range snap.members[user] {
		groups[g] = true
	}
	rel = strings.TrimPrefix(path.Clean("/"+rel), "/")
	if rel == "." {
		rel = ""
	}
	d := Decision{Managed: true}
	for _, r := range rules {
		if r.SubjectKind == SubjectUser && r.Subject != user {
			continue
		}
		if r.SubjectKind == SubjectGroup && !groups[r.Subject] {
			continue
		}
		// visible is the best access anywhere in the subtree at rel: a folder appears because something in it (or
		// above it) is shared, while path is only what applies here.
		if (covers(r.Path, rel) || covers(rel, r.Path)) && r.Level > d.Visible {
			d.Visible = r.Level
		}
		if covers(r.Path, rel) && r.Level > d.Path {
			d.Path = r.Level
		}
	}
	return d, nil
}

// covers reports whether a rule on folder applies to rel: the rule's folder is an ancestor of it (the empty folder is
// the root and covers everything).
func covers(folder, rel string) bool {
	if folder == "" {
		return true
	}
	return rel == folder || strings.HasPrefix(rel, folder+"/")
}

// ModulesFor returns the modules an account may use, plus the tags that apply to it (its own and its groups'). The
// administrator role keeps every module, so an administrator can never lock themselves out; a denied module or a known
// tag (noVm, noTerminal, …) removes it for everyone else. A failure reading the database yields the role default:
// module visibility is UX, not data isolation.
func (p *Policy) ModulesFor(ctx context.Context, user, role string) ModuleSet {
	if role == "admin" {
		return ModuleSet{Allowed: append([]string(nil), Modules...), Tags: []string{}}
	}
	set := ModuleSet{Allowed: DefaultModules(), Tags: []string{}}
	if p == nil || p.Store == nil {
		return set
	}
	snap, err := p.load(ctx, time.Now())
	if err != nil {
		return set
	}
	allowed := map[string]bool{}
	for _, m := range set.Allowed {
		allowed[m] = true
	}
	keys := []string{SubjectUser + ":" + user}
	for _, g := range snap.members[user] {
		keys = append(keys, SubjectGroup+":"+g)
	}
	seenTag := map[string]bool{}
	for _, key := range keys {
		for _, tg := range snap.tags[key] {
			if !seenTag[strings.ToLower(tg)] {
				seenTag[strings.ToLower(tg)] = true
				set.Tags = append(set.Tags, tg)
			}
		}
		for m := range snap.denied[key] {
			delete(allowed, m)
		}
	}
	// A known tag is shorthand for a denial: it wins over the default set.
	for _, tg := range set.Tags {
		if m, ok := tagModules[strings.ToLower(tg)]; ok {
			delete(allowed, m)
		}
	}
	set.Allowed = set.Allowed[:0]
	for _, m := range Modules {
		if allowed[m] {
			set.Allowed = append(set.Allowed, m)
		}
	}
	return set
}

// PoolHidden reports whether a tag hides a storage pool from an account: `noPool1` (or `noPool:1`) hides the pool named
// `1`, case-insensitively. The account's own tags and its groups' tags apply. Like module denials, the administrator
// role is exempt, so an administrator can always reach the pool and remove the tag.
func (p *Policy) PoolHidden(ctx context.Context, user, role, pool string) bool {
	if role == "admin" || pool == "" || p == nil || p.Store == nil {
		return false
	}
	snap, err := p.load(ctx, time.Now())
	if err != nil {
		return false // hiding a pool is UX, not isolation: a database hiccup must not hide data from an administrator
	}
	keys := []string{SubjectUser + ":" + user}
	for _, g := range snap.members[user] {
		keys = append(keys, SubjectGroup+":"+g)
	}
	name := strings.ToLower(strings.TrimSpace(pool))
	for _, key := range keys {
		for _, tg := range snap.tags[key] {
			rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(tg)), "nopool")
			if !ok {
				continue
			}
			if strings.TrimLeft(rest, ":-_ ") == name {
				return true
			}
		}
	}
	return false
}

// Levels implements files.Authorizer. The database is read through the cached snapshot; a failure fails closed (the
// root is treated as managed with no access) rather than falling back to the Linux groups.
// ForgetUser drops the cached snapshot after an account deletion: the next decision reloads.
func (p *Policy) ForgetUser(ctx context.Context, username string) error {
	if p == nil || p.Store == nil {
		return nil
	}
	err := p.Store.RemoveUser(ctx, username)
	p.Invalidate()
	return err
}

func (p *Policy) Levels(user, rootPath, rel string) (files.Level, files.Level, bool) {
	d, err := p.Decide(context.Background(), user, rootPath, rel)
	if err != nil {
		return files.LevelNone, files.LevelNone, true
	}
	return d.Path, d.Visible, d.Managed
}

// SortRules orders rules the way the UI shows them: by root, then from the shallowest folder down.
func SortRules(rules []Rule) {
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Root != rules[j].Root {
			return rules[i].Root < rules[j].Root
		}
		if rules[i].Path != rules[j].Path {
			return rules[i].Path < rules[j].Path
		}
		if rules[i].SubjectKind != rules[j].SubjectKind {
			return rules[i].SubjectKind < rules[j].SubjectKind
		}
		return rules[i].Subject < rules[j].Subject
	})
}
