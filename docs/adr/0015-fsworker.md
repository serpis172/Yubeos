# ADR-0015: Per-session file workers running as the user (pending spike S-2)

**Status:** Accepted — stage 1 shipped 2026-12-04, stage 2 worker delivered 2026-12-08, stage 3 wired 2026-12-09 (kernel enforcement in force; the two-account acceptance test is open) · **Date:** 2026-11-11

## Context
File operations must obey real Linux permissions. Go cannot safely change credentials per request.

## Decision
A small static `yubeos-fsworker` is started by the helper with the user's credentials per active session and controlled over a socketpair; file descriptors are returned for bulk transfer; paths resolved with `openat2(RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS)`.

## Consequences
Kernel enforces permissions; extra process per active user; spawn latency on first access.

## Alternatives considered
Run `yubeosd` as root and emulate permissions: rejected. `setfsuid` per thread: not reliable in Go's scheduler.

## Addendum (2026-12-04): staged adoption

The design above is adopted as the target, but not as the first step. Shipping only the worker would leave every existing install with no filter at all until it is finished, and the worker is the larger half of the work; shipping only a filter would never satisfy the acceptance criterion that says the kernel decides.

So the decision is a staged one (option C in the Item 7 discussion):

1. **Application filter (delivered 2026-12-04).** `files.roots` accepts objects `{path, label, groups, mode}` next to the string form; a string root keeps today's meaning (visible to every signed-in user) and is flagged by `doctor` so existing installations are not locked out silently. The API resolves the visible roots per principal (the caller's Linux groups, 30 s cache, fail closed) and refuses a hidden root before touching the disk; `mode: ro` is enforced server-side. Token scopes were enforced in the same change.
2. **Worker.** `cmd/yubeos-fsworker` spawned by the helper with the user's `Credential`, one per active session, idle-killed after 5 minutes, `openat2(RESOLVE_BENEATH|RESOLVE_NO_SYMLINKS)`, bulk data over `SCM_RIGHTS`. When it lands, the filter is an optimisation and the kernel enforces the rule; the containment check in `internal/privd/shares.go` stays as it is.

Consequence for packaging: writes stop happening in `yubeosd`, so `ReadWritePaths=` moves to `yubeos-priv.service` in the same change that introduces the worker, and `yubeosd` goes back to a read-only filesystem. API tokens act as their creator and the scopes are enforced with the same change ([ROADMAP Item 7](../ROADMAP.md)).

Alternatives rejected: application filter alone (a bug in `yubeosd` becomes a data leak, and SMB would keep using real uids against a different rule set); worker alone (the window with no filter at all).

## Addendum (2026-12-08): stage 2 built

`cmd/yubeos-fsworker` now exists, is built by `make build` and is registered by `yubeos-priv` as `fsworker.spawn`: the helper spawns it with the account's `Credential` (uid, gid, supplementary groups) over a socketpair and hands the daemon-side endpoint back with `SCM_RIGHTS`, refusing uid 0 and, without root, any account but its own. The protocol (`internal/fsworker`) is length-prefixed JSON with unknown fields refused and a 1 MiB frame cap; operations are `list`, `stat`, `open`, `mkdir`, `rename`, `remove` and `ping`, paths resolve through `os.Root` inside a root named per request, open flags are masked, and bulk data travels as a descriptor. The worker exits after five idle minutes.

What this addendum does **not** claim: `/files/*` still executes in `yubeosd`, so the kernel does not decide yet and SMB/NFS do not necessarily agree with the File Explorer. Switching `internal/files` onto a per-session worker, moving the generated `ReadWritePaths=` drop-in to `yubeos-priv.service` and passing the two-account acceptance test are the next change, and until they land the trade-off in [ARCHITECTURE §15](../ARCHITECTURE.md#15-trade-offs-and-what-we-will-revisit) stays open.

## Addendum (2026-12-09): stage 3, the switch

The decision above is now implemented. `internal/files` hands list, stat, download, upload, mkdir, rename, delete, view, save and ZIP extraction to the worker; the daemon keeps the policy half and refuses before any call, and a failed spawn is an error rather than a fall back to `yubeos`. Sessions are cached per account for a minute, shorter than the worker's five-minute idle exit, so a cached session is never a dead one.

Three parts of the decision are worth writing down, because they are what makes the switch safe rather than merely present:

1. **The drop-in moved.** `ReadWritePaths=` for `files.roots` now lives in `/etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf`; `yubeosd.service` has none, which is the "read-only file system again" half of the consequence above. `yubeosctl dropin`, the package's `postinst`/`postrm` and the `doctor` check follow the same path, and `postrm` also removes the drop-in an older install left on `yubeosd.service`.
2. **Extraction had to move with it**, otherwise a packaged install would have lost `POST /files/extract` the moment the daemon lost its write access. The daemon reads the archive (a read inside a root is allowed under `ProtectSystem=strict`), the worker creates every folder and member.
3. **The two paths answer the same way.** The worker reports the `lstat` view (`link`, `regular`), so a symlink, a device or a FIFO is refused as text by both the local and the worker path instead of one of them following the link. Every call also carries the request's context, so a closed tab cancels the worker call.

At the time of this addendum, `Archive` still read as the daemon (TD-042, closed 2026-12-10: the ZIP download now walks the worker too) and the two-account acceptance test on a real host (two Linux accounts in one root, SMB/NFS agreement) stayed open — that test is still open today (RELEASE §3 P4). The worker protocol and the transport are covered by tests that run the real worker over a socketpair.
