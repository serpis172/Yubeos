//go:build linux

package privd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var restoreTempSeq atomic.Uint64

// restoreFileFromSnapshot copies <root>/.zfs/snapshot/<snapshot>/<rel> over <root>/<rel> and returns the size.
//
// Both sides are resolved by the kernel relative to a directory descriptor, never by string concatenation followed by
// a check: every component is opened with O_NOFOLLOW and, on Linux, the whole source path in one openat2 call with
// RESOLVE_NO_SYMLINKS. A symlink anywhere in the snapshot path or in the live path is therefore refused, including one
// that replaces a real directory between a check and the open — there is no window in which a dataset user can have
// root read a host file through the snapshot or write one outside the dataset.
func restoreFileFromSnapshot(root, snapshot, rel string) (int64, error) {
	rootfd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, fmt.Errorf("cannot open the mountpoint %q: %w", root, err)
	}
	defer unix.Close(rootfd)

	snapfd, err := openDirNoSymlink(rootfd, ".zfs/snapshot/"+snapshot)
	if err != nil {
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) {
			return 0, fmt.Errorf("snapshot %q: %w", snapshot, os.ErrNotExist)
		}
		return 0, fmt.Errorf("cannot open the snapshot directory: %w", err)
	}
	defer unix.Close(snapfd)

	// O_NONBLOCK keeps a FIFO in the snapshot from hanging the helper; it does nothing on a regular file.
	srcfd, err := openNoSymlink(snapfd, rel, unix.O_RDONLY|unix.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENOTDIR):
		return 0, fmt.Errorf("%q: %w", rel, os.ErrNotExist)
	case err != nil && isSymlinkRefusal(err):
		return 0, refuseRestore("%q is a symlink or leads outside the snapshot; a symlink is not restored as a file", rel)
	case err != nil:
		return 0, fmt.Errorf("cannot read %q in the snapshot: %w", rel, err)
	}
	src := os.NewFile(uintptr(srcfd), rel)
	defer src.Close()
	sfi, err := src.Stat()
	if err != nil {
		return 0, fmt.Errorf("cannot stat %q: %w", rel, err)
	}
	if sfi.IsDir() {
		return 0, refuseRestore("a directory is restored by rolling back the dataset, not file by file")
	}
	if !sfi.Mode().IsRegular() {
		return 0, refuseRestore("only regular files can be restored")
	}

	dstfd, err := ensureRestoreDir(rootfd, filepath.Dir(rel))
	if err != nil {
		if isSymlinkRefusal(err) || errors.Is(err, unix.ENOTDIR) {
			return 0, refuseRestore("%q is a symlink or not a directory; nothing was written", filepath.Dir(rel))
		}
		return 0, fmt.Errorf("cannot prepare the destination in the dataset: %w", err)
	}
	defer unix.Close(dstfd)
	return writeRestoreFile(src, sfi, dstfd, rel)
}

// openNoSymlink resolves rel under dirfd and returns a descriptor, refusing every symlink on the way. flags and mode
// apply to the final component; O_NOFOLLOW and O_CLOEXEC are always added. openat2 resolves the whole path in one
// syscall, so a component swapped for a symlink mid-walk is caught by the kernel rather than by a prior Lstat.
func openNoSymlink(dirfd int, rel string, flags int, mode uint32) (int, error) {
	how := &unix.OpenHow{
		Flags:   uint64(flags) | unix.O_CLOEXEC | unix.O_NOFOLLOW,
		Mode:    uint64(mode),
		Resolve: unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH,
	}
	for attempt := 0; ; attempt++ {
		fd, err := unix.Openat2(dirfd, rel, how)
		if err == nil {
			return fd, nil
		}
		// A rename of a component while resolving can need a retry; anything else is final.
		if errors.Is(err, unix.EAGAIN) && attempt < 3 {
			continue
		}
		// ENOSYS: kernel before 5.6. EPERM: a seccomp/AppArmor filter that hides openat2. The component walk below
		// keeps the same guarantee, one descriptor per component.
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EPERM) {
			return openNoSymlinkWalk(dirfd, rel, flags, mode)
		}
		return -1, err
	}
}

// openNoSymlinkWalk is the fallback for a kernel without openat2. Each component is opened relative to the previous
// descriptor with O_NOFOLLOW, so the opened directory is the one the next component is resolved against: a swap fails
// with ELOOP at the open instead of being followed.
func openNoSymlinkWalk(dirfd int, rel string, flags int, mode uint32) (int, error) {
	parts := strings.Split(rel, "/")
	cur := dirfd
	for i, part := range parts {
		f, m := flags, mode
		if i < len(parts)-1 {
			f, m = unix.O_RDONLY|unix.O_DIRECTORY, 0
		}
		fd, err := unix.Openat(cur, part, f|unix.O_NOFOLLOW|unix.O_CLOEXEC, m)
		if errors.Is(err, unix.ENOTDIR) {
			// O_DIRECTORY|O_NOFOLLOW reports a symlink as ENOTDIR; ask again without following it to keep the
			// caller's "a symlink is ELOOP" contract. This only classifies an error that already stopped the walk.
			var st unix.Stat_t
			if ferr := unix.Fstatat(cur, part, &st, unix.AT_SYMLINK_NOFOLLOW); ferr == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK {
				err = unix.ELOOP
			}
		}
		if cur != dirfd {
			_ = unix.Close(cur)
		}
		if err != nil {
			return -1, err
		}
		cur = fd
	}
	return cur, nil
}

func openDirNoSymlink(dirfd int, rel string) (int, error) {
	return openNoSymlink(dirfd, rel, unix.O_RDONLY|unix.O_DIRECTORY, 0)
}

// ensureRestoreDir returns a descriptor for <root>/<relDir>, creating missing components with mkdirat and opening every
// one of them with O_NOFOLLOW. A symlink or a regular file in the middle is a refusal, not something to walk through.
func ensureRestoreDir(rootfd int, relDir string) (int, error) {
	cur, err := unix.Dup(rootfd)
	if err != nil {
		return -1, err
	}
	unix.CloseOnExec(cur)
	done := false
	defer func() {
		if !done {
			_ = unix.Close(cur)
		}
	}()
	for _, part := range strings.Split(relDir, "/") {
		if part == "" || part == "." {
			continue
		}
		fd, err := openDirNoSymlink(cur, part)
		if errors.Is(err, unix.ENOENT) {
			if err := unix.Mkdirat(cur, part, 0o755); err != nil && !errors.Is(err, unix.EEXIST) {
				return -1, err
			}
			fd, err = openDirNoSymlink(cur, part)
		}
		if err != nil {
			return -1, err
		}
		_ = unix.Close(cur)
		cur = fd
	}
	done = true
	return cur, nil
}

// writeRestoreFile writes to a temporary file inside the destination directory and renames it over the target, so an
// interrupted restore never leaves a half-written file. Ownership, mode and mtime come from the snapshot. A symlink
// or directory already at the target is refused; one planted after the check is replaced by the rename, never followed.
func writeRestoreFile(src *os.File, sfi os.FileInfo, dirfd int, rel string) (int64, error) {
	base := filepath.Base(rel)
	if err := refuseNonRegularTarget(dirfd, base, rel); err != nil {
		return 0, err
	}
	tmpfd, tmpName, err := createRestoreTemp(dirfd)
	if err != nil {
		return 0, err
	}
	tmp := os.NewFile(uintptr(tmpfd), tmpName)
	cleanup := func() {
		_ = tmp.Close()
		_ = unix.Unlinkat(dirfd, tmpName, 0)
	}
	size, err := io.Copy(tmp, src)
	if err != nil {
		cleanup()
		return 0, err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return 0, err
	}
	if err := unix.Fchmod(tmpfd, uint32(sfi.Mode().Perm())); err != nil {
		cleanup()
		return 0, err
	}
	if st, ok := sfi.Sys().(*syscall.Stat_t); ok {
		if err := unix.Fchown(tmpfd, int(st.Uid), int(st.Gid)); err != nil {
			cleanup()
			return 0, err
		}
	}
	now := time.Now()
	if err := unix.Futimes(tmpfd, []unix.Timeval{
		unix.NsecToTimeval(now.UnixNano()),
		unix.NsecToTimeval(sfi.ModTime().UnixNano()),
	}); err != nil {
		cleanup()
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return 0, err
	}
	if err := unix.Renameat(dirfd, tmpName, dirfd, base); err != nil {
		_ = unix.Unlinkat(dirfd, tmpName, 0)
		return 0, err
	}
	return size, nil
}

func refuseNonRegularTarget(dirfd int, base, rel string) error {
	var st unix.Stat_t
	err := unix.Fstatat(dirfd, base, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return refuseRestore("%q is not a regular file; nothing was overwritten", rel)
	}
	return nil
}

// createRestoreTemp opens a fresh 0600 file next to the target with O_EXCL and O_NOFOLLOW, so the name cannot be a
// pre-planted symlink. The pid and a process-wide counter make a collision all but impossible, and O_EXCL refuses one.
func createRestoreTemp(dirfd int) (int, string, error) {
	for attempt := 0; attempt < 8; attempt++ {
		name := fmt.Sprintf(".yubeos-restore-%d-%d", os.Getpid(), restoreTempSeq.Add(1))
		fd, err := unix.Openat(dirfd, name,
			unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return -1, "", err
		}
		return fd, name, nil
	}
	return -1, "", fmt.Errorf("cannot create a temporary file next to the target")
}

// isSymlinkRefusal reports the errors openat2/openat raise for a symlink (ELOOP) or for a path that would leave the
// starting directory (EXDEV from RESOLVE_BENEATH).
func isSymlinkRefusal(err error) bool {
	return errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EXDEV)
}
