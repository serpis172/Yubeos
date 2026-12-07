package privd

import (
	"bufio"
	"os"
	"os/user"
	"strconv"
	"strings"
)

// account is a resolved Linux account. It lives here, not in pty.go, because opening a terminal for it is Linux-only
// while the account-management methods (users.go, smbusers.go) are compiled on every platform — that keeps the
// non-Linux build of this package (make cross-build) checking the same code the helper ships.
type account struct {
	name   string
	uid    int
	gid    int
	home   string
	shell  string
	groups []int
}

// lookupAccount resolves name to uid/gid/home/shell/groups. The shell comes from /etc/passwd (os/user does not
// expose it); home falls back to the passwd entry when os/user has none.
func lookupAccount(name string) (*account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return nil, err
	}
	a := &account{name: u.Username, uid: uid, gid: gid, home: u.HomeDir, shell: "/bin/sh"}
	if shell, home := passwdFields(u.Uid); shell != "" {
		a.shell = shell
		if home != "" {
			a.home = home
		}
	}
	if ids, err := u.GroupIds(); err == nil {
		for _, s := range ids {
			if g, err := strconv.Atoi(s); err == nil && g >= 0 && g != gid {
				a.groups = append(a.groups, g)
			}
		}
	}
	if !strings.HasPrefix(a.home, "/") {
		a.home = "/"
	}
	return a, nil
}

// groupNames resolves the supplementary group ids to names. An id no group answers for is returned separately: the
// caller must not replace the account's group list while one is present, because the ids it cannot name would be lost.
func (a *account) groupNames() (names, unresolved []string) {
	names = make([]string, 0, len(a.groups))
	for _, gid := range a.groups {
		if g, err := user.LookupGroupId(strconv.Itoa(gid)); err == nil {
			names = append(names, g.Name)
			continue
		}
		unresolved = append(unresolved, strconv.Itoa(gid))
	}
	return names, unresolved
}

// passwdFields reads the login shell and home directory for uid from /etc/passwd.
func passwdFields(uid string) (shell, home string) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		parts := strings.Split(sc.Text(), ":")
		if len(parts) < 7 || parts[2] != uid {
			continue
		}
		return parts[6], parts[5]
	}
	return "", ""
}
