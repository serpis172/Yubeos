package privd

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/serpis172/Yubeos/internal/linuxacct"
	"github.com/serpis172/Yubeos/internal/priv"
)

// Ordinary Linux accounts created from Settings → Access (docs/modules/access.md §6). Samba authenticates a Unix
// account and the terminal runs as one, so an account that lives only in Yubeos cannot use either until it has one.
// This method is registered by yubeos-userd, a dedicated root service with its own unit and AppArmor profile: `useradd`
// has to create files in /etc (its lock and backup entries), which yubeos-priv — the process that holds credentials and
// second factors — is deliberately not allowed to do. One mutating method with a fixed argv: nothing here runs a
// caller's command (the other method the service registers is the `system.ping` liveness probe). The account itself is
// created by internal/linuxacct, the same code `yubeosctl user add --linux` runs, so both paths produce the same
// account, in the same home.
var (
	// homeRoot holds the home directories of the accounts created here. A variable so tests can point it at a
	// temporary directory.
	homeRoot = linuxacct.HomeRoot
	// lookupLinuxUser is replaced in tests (they cannot create system accounts).
	lookupLinuxUser = lookupAccount
)

// reservedUsers are names the page must never hand out: the package's own service accounts (yubeos, yubeosd,
// yubeos-priv, yubeos-userd) are matched by prefix below.
var reservedUsers = map[string]bool{"root": true, "nobody": true, "nogroup": true, "daemon": true, "bin": true, "sys": true}

// UserOptions are the Yubeos groups a created account joins: the group is what gives a Linux-backed account its role,
// so the role the page chose decides it. Flags of yubeos-userd, which does not read the daemon configuration.
type UserOptions struct{ AdminGroup, UserGroup string }

// RegisterUsers adds the account-creation method. Only yubeos-userd registers it.
func RegisterUsers(s *Server, opts UserOptions) {
	if opts.AdminGroup == "" {
		opts.AdminGroup = "yubeos-admin"
	}
	if opts.UserGroup == "" {
		opts.UserGroup = "yubeos-user"
	}
	s.Register(Method{Name: "users.create", Class: Mutate, Handle: func(ctx context.Context, _ priv.Meta, raw json.RawMessage) (any, error) {
		return usersCreate(ctx, opts, raw)
	}})
}

type createLinuxInput struct {
	User  string `json:"user"`
	Admin bool   `json:"admin"`
}

func usersCreate(ctx context.Context, opts UserOptions, raw json.RawMessage) (any, error) {
	in, err := Decode[createLinuxInput](raw)
	if err != nil {
		return nil, err
	}
	if !linuxacct.ValidName(in.User) {
		return nil, priv.Errorf(priv.CodeInvalidParams, "invalid user name")
	}
	if reservedUsers[in.User] || strings.HasPrefix(in.User, "yubeos") {
		return nil, priv.Errorf(priv.CodeInvalidParams, "%q is reserved for Yubeos itself", in.User)
	}
	group := opts.UserGroup
	if in.Admin {
		group = opts.AdminGroup
	}
	acct, err := linuxacct.Create(ctx, in.User, linuxacct.Options{
		Groups:   []string{group},
		HomeBase: homeRoot,
		Lookup:   linuxAccount,
	})
	if err != nil {
		switch {
		case errors.Is(err, linuxacct.ErrInvalidName):
			return nil, priv.Errorf(priv.CodeInvalidParams, "invalid user name")
		case errors.Is(err, linuxacct.ErrExists):
			return nil, priv.Errorf(priv.CodeInvalidParams, "%q is taken on this machine and was not created by Yubeos; map it in Settings → Access instead", in.User)
		default:
			return nil, priv.Errorf(priv.CodeUnavailable, "%v", err)
		}
	}
	return struct {
		User string `json:"user"`
		UID  int    `json:"uid"`
		Home string `json:"home"`
	}{in.User, acct.UID, acct.Home}, nil
}

// linuxAccount adapts the helper's passwd lookup (which also knows the shell and the groups) to the shared creator.
func linuxAccount(name string) (linuxacct.Account, bool) {
	a, err := lookupLinuxUser(name)
	if err != nil || a == nil {
		return linuxacct.Account{}, false
	}
	return linuxacct.Account{Name: a.name, UID: a.uid, GID: a.gid, Home: a.home}, true
}
