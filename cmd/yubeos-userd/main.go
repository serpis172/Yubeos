// Command yubeos-userd is the account service: the one root process allowed to create Linux accounts, so that
// Settings → Access can add the account Samba and the terminal need without a shell (docs/modules/access.md §6).
//
// It is a separate service on purpose. `useradd` writes the account databases in /etc, and yubeos-priv — the helper
// that holds password verifiers, TOTP secrets and recovery codes — runs with a sandbox and an AppArmor profile that
// deny exactly that. Rather than widen the helper, this service gets its own unit and its own profile, exposes a single
// method (users.create, plus the liveness probe) with a fixed argv, and listens on its own socket, reachable only by
// root and the daemon user.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"

	"github.com/serpis172/Yubeos/internal/config"
	"github.com/serpis172/Yubeos/internal/privd"
	"github.com/serpis172/Yubeos/internal/version"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("yubeos-userd", flag.ContinueOnError)
	var (
		socket     = fs.String("socket", "/run/yubeos-userd/users.sock", "Unix socket path")
		daemonUser = fs.String("daemon-user", "yubeos", "Linux user the yubeosd daemon runs as (allowed peer)")
		extraUIDs  = fs.String("allow-uid", "", "additional peer uids, comma-separated (tests/development only)")
		group      = fs.String("socket-group", "", "group that owns the socket (default: the daemon user's primary group)")
		configPath = fs.String("config", "", "config file (default: /etc/yubeos/config.yaml if present)")
		logLevel   = fs.String("log-level", "info", "debug|info|warn|error")
		showVer    = fs.Bool("version", false, "print version and exit")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVer {
		fmt.Printf("yubeos-userd %s (%s)\n", version.Version, version.Commit)
		return 0
	}
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(*logLevel))
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))

	allowed := []uint32{0} // root: yubeosctl and the operator
	sockGroup := *group
	if u, err := user.Lookup(*daemonUser); err == nil {
		if id, err := strconv.ParseUint(u.Uid, 10, 32); err == nil {
			allowed = append(allowed, uint32(id))
		}
		if sockGroup == "" {
			if g, err := user.LookupGroupId(u.Gid); err == nil {
				sockGroup = g.Name
			}
		}
	} else if *extraUIDs == "" {
		log.Error("daemon user not found; create it or pass --allow-uid", "user", *daemonUser)
		return 1
	}
	for _, s := range strings.Split(*extraUIDs, ",") {
		if s = strings.TrimSpace(s); s != "" {
			id, err := strconv.ParseUint(s, 10, 32)
			if err != nil {
				fmt.Fprintln(os.Stderr, "yubeos-userd: invalid --allow-uid:", s)
				return 2
			}
			allowed = append(allowed, uint32(id))
		}
	}
	if os.Geteuid() != 0 {
		log.Warn("not running as root: development mode, accounts cannot be created")
	}

	// The Yubeos groups come from the same configuration the daemon reads, so the two cannot disagree about which group
	// an administrator's Linux account belongs to.
	cfgPath := *configPath
	if cfgPath == "" {
		if _, err := os.Stat("/etc/yubeos/config.yaml"); err == nil {
			cfgPath = "/etc/yubeos/config.yaml"
		}
	}
	cfg, err := config.Load(cfgPath, os.Environ())
	if err != nil {
		log.Error("configuration", "err", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	syscall.Umask(0o077)
	srv := privd.NewServer(log, allowed...)
	// users.create: the whole point of this service. The Yubeos group comes from these flags rather than the caller, so
	// the page cannot ask for a group of its choosing.
	privd.RegisterUsers(srv, privd.UserOptions{AdminGroup: cfg.Auth.AdminGroup, UserGroup: cfg.Auth.UserGroup})
	privd.RegisterSystem(srv) // system.ping: `yubeosctl doctor` checks that the service is up

	if err := os.MkdirAll(dirOf(*socket), 0o755); err != nil {
		log.Error("socket dir", "err", err)
		return 1
	}
	ln, err := privd.ListenUnix(*socket, sockGroup)
	if err != nil {
		log.Error("listen", "err", err)
		return 1
	}
	log.Info("yubeos-userd started", "version", version.Version, "socket", *socket, "allowedUIDs", allowed,
		"adminGroup", cfg.Auth.AdminGroup, "userGroup", cfg.Auth.UserGroup, "methods", len(srv.Methods()))
	if err := srv.Serve(ctx, ln); err != nil {
		log.Error("serve", "err", err)
		return 1
	}
	_ = os.Remove(*socket)
	log.Info("yubeos-userd stopped")
	return 0
}

func dirOf(p string) string {
	if i := strings.LastIndexByte(p, '/'); i > 0 {
		return p[:i]
	}
	return "."
}
