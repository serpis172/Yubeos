# ADR-0015: Per-session file workers running as the user (pending spike S-2)

**Status:** Proposed · **Date:** 2026-11-11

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
