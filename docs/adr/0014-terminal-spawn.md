# ADR-0014: Terminal sessions as systemd transient units (fallback implemented, spike S-3 pending)

**Status:** Accepted with the fallback below · **Date:** 2026-11-11 · **Updated:** 2026-11-28

## Context
A shell spawned as a child of the sandboxed helper would inherit restrictions (e.g. NoNewPrivileges) and break `sudo`; sessions should also be visible/manageable by the OS.

## Decision
Spawn shells through `systemd-run --pty --uid=<user> --property=PAMName=login` from the helper, pass the PTY master FD to `yubeosd` (SCM_RIGHTS). Fallback if the spike fails: `fork` + `Credential` + `setsid` + `TIOCSCTTY` from a *separate, unsandboxed* spawner process.

## Consequences
Clean cgroup/session semantics and working `sudo`; depends on systemd behaviour validated in spike S-3 (criteria in terminal spec).

## Implementation note (2026-11-28)
Spike S-3 could not be executed in the build environment (no systemd), so Phase 3 ships the documented
fallback: `yubeos-priv` opens the PTY pair, starts the account's login shell with `fork + Credential + setsid +
TIOCSCTTY` and returns the master fd to `yubeosd` with `SCM_RIGHTS`. `sudo` works because the shell owns its
terminal and runs as the target uid; the session is **not** visible to `loginctl` and PAM session modules do
not run. TD-033 tracks switching to `systemd-run --pty` after running S-3 on Ubuntu 24.04 and Debian 13.

## Alternatives considered
Always-fork from helper: sandbox inheritance problem. `ttyd`/Cockpit terminal: extra component and auth bridge.
