package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/serpis172/Yubeos/internal/sysdunit"
)

// runSystemctl is replaced in tests.
var runSystemctl = func(args ...string) error {
	out, err := exec.Command("systemctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl %v: %v: %s", args, err, out)
	}
	return nil
}

// dropinCmd renders the systemd drop-in that lists files.roots in ReadWritePaths= of yubeos-priv.service
// (internal/sysdunit): without it the File Explorer cannot write anywhere, because the per-user worker the helper
// starts runs with ProtectSystem=strict.
func dropinCmd(args []string, out, errw io.Writer) int {
	fs := flag.NewFlagSet("dropin", flag.ContinueOnError)
	fs.SetOutput(errw)
	var c common
	c.flags(fs)
	dir := fs.String("dir", sysdunit.DropInDir, "drop-in directory of "+sysdunit.Unit)
	printOnly := fs.Bool("print", false, "print the drop-in instead of writing it")
	check := fs.Bool("check", false, "exit 1 if the installed drop-in does not match the configuration")
	reload := fs.Bool("reload", false, "after writing, run systemctl daemon-reload and restart yubeosd if it is running")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	res, err := sysdunit.RenderRootsDropIn(cfg.Files.RootPaths())
	if err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err)
		return 1
	}
	for _, s := range res.Skipped {
		fmt.Fprintf(errw, "warning: files.roots entry %s will stay read-only: %s\n", s.Path, s.Reason)
	}
	path := filepath.Join(*dir, sysdunit.DropInName)
	switch {
	case *printOnly:
		fmt.Fprint(out, res.Content)
		return 0
	case *check:
		if state := dropinState(path, res.Content); state != "" {
			fmt.Fprintf(errw, "yubeosctl: %s %s — run: sudo yubeosctl dropin --reload\n", path, state)
			return 1
		}
		fmt.Fprintf(out, "%s is up to date\n", path)
		return 0
	}
	if err := writeFileAtomic(path, []byte(res.Content), 0o644); err != nil {
		fmt.Fprintln(errw, "yubeosctl:", err, "(are you root: sudo yubeosctl dropin?)")
		return 1
	}
	fmt.Fprintf(out, "wrote %s (%d writable root(s))\n", path, len(res.Writable))
	if !*reload {
		fmt.Fprintln(out, "apply it with: sudo systemctl daemon-reload && sudo systemctl try-restart "+sysdunit.Unit)
		return 0
	}
	for _, a := range [][]string{{"daemon-reload"}, {"try-restart", sysdunit.Unit}} {
		if err := runSystemctl(a...); err != nil {
			fmt.Fprintln(errw, "yubeosctl:", err)
			return 1
		}
	}
	fmt.Fprintln(out, "systemd reloaded, "+sysdunit.Unit+" restarted if it was running")
	return 0
}

// dropinState is "" when the installed file equals want, otherwise why it does not.
func dropinState(path, want string) string {
	got, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		return "does not exist (the file worker cannot write under the roots while ProtectSystem=strict is set)"
	case err != nil:
		return "cannot be read: " + err.Error()
	case string(got) != want:
		return "is out of date with files.roots"
	}
	return ""
}

// writeFileAtomic replaces path through a temporary file in the same directory (creating the directory).
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".yubeos-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
