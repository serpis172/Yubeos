// Command yubeos-fsworker is the per-session file worker of docs/adr/0015-fsworker.md: it runs with one Linux
// account's credentials and executes file operations relative to a root with os.Root, so the kernel enforces that
// account's permissions. It is started by yubeos-priv (fsworker.spawn) and driven over a socketpair; it has no
// network, no arguments from the daemon beyond the descriptor number, and exits after five idle minutes.
package main

import (
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"

	"github.com/serpis172/Yubeos/internal/fsworker"
	"github.com/serpis172/Yubeos/internal/version"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	fs := flag.NewFlagSet("yubeos-fsworker", flag.ContinueOnError)
	fd := fs.Int("fd", 3, "socketpair descriptor passed by the helper")
	logLevel := fs.String("log-level", "warn", "debug|info|warn|error")
	showVer := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVer {
		fmt.Printf("yubeos-fsworker %s (%s)\n", version.Version, version.Commit)
		return 0
	}
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(*logLevel))
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: lvl}))
	if *fd < 0 {
		log.Error("invalid descriptor")
		return 2
	}
	file := os.NewFile(uintptr(*fd), "fsworker-socket")
	if file == nil {
		log.Error("no socket descriptor", "fd", *fd)
		return 1
	}
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		log.Error("socket", "err", err)
		return 1
	}
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		_ = conn.Close()
		log.Error("the descriptor is not a Unix socket")
		return 1
	}
	if err := fsworker.Serve(uc, log); err != nil {
		log.Error("serve", "err", err)
		return 1
	}
	return 0
}
