# Code Review Standard

Every PR is reviewed against these dimensions. Reviewers use the checklist; authors self-review first.

## Severity

🔴 **Blocker** (security, data loss, correctness, contract break) · 🟠 **Should fix** (performance, reliability, maintainability) · 🟡 **Suggestion** · 🟢 **Praise** (say what is good).

## 1. Security (all PRs; mandatory deep pass for `internal/privd`, `internal/auth`, `internal/files`, `internal/addons`)

- [ ] AuthN/AuthZ: route metadata present and default-deny preserved; no ad-hoc role checks.
- [ ] Input: validated at the boundary (type, length, charset, range); identifiers re-resolved from fresh state.
- [ ] Injection: no shell, no string-built commands/SQL; args are `[]string`, SQL parameterised; `--` separators/option-injection guarded.
- [ ] Path handling: canonicalised; no traversal/symlink escape/TOCTOU; `openat2` semantics where applicable.
- [ ] Secrets: none in code, logs, errors, audit params, or URLs.
- [ ] Output: no HTML from untrusted data; downloads `attachment`; CSP unaffected.
- [ ] SSRF/egress: only allow-listed hosts; redirects limited; response size/time caps.
- [ ] Privileged method: has schema, class, audit event, hostile-input test; destructive ⇒ step-up.
- [ ] Concurrency: no shared mutable state without sync; no check-then-act on filesystem/DB.

## 2. Correctness

- [ ] Edge cases: empty, huge, Unicode, concurrent modification, partial failure, retries, restarts mid-job.
- [ ] Errors wrapped and mapped to the right problem type; no swallowed errors; `context` cancellation honoured.
- [ ] Idempotency of reconcilers/jobs; atomic writes (`tmp + fsync + rename`).
- [ ] Time via injected clock; monotonic deltas for rates; counter wraps handled.
- [ ] Parsers tolerate unknown fields/versions; have golden + fuzz tests.

## 3. Performance and resources

- [ ] No unbounded queries/loops/allocations; pagination; streaming for large bodies.
- [ ] No N+1 database access; indexes exist for new filters/sorts.
- [ ] Goroutines and file descriptors have owners and are released; no leaks on client disconnect.
- [ ] Frontend: virtualised lists, memoised heavy components, WS frames batched, bundle budget respected.

## 4. Maintainability

- [ ] Layering respected (modules don't import each other; shared infra only).
- [ ] Naming, single responsibility, no duplication of an existing helper (search before adding).
- [ ] Comments explain *why*; non-obvious logic documented; public behaviour documented in `docs/`.
- [ ] Tests meaningful (fail when the logic breaks), no sleep-based flakiness.
- [ ] No new dependency without ADR-0013 justification.

## 5. Contracts and UX

- [ ] OpenAPI/schemas/DATA-MODEL updated *first*; generated client up to date; backward compatible.
- [ ] i18n keys for `en` + `it`; states (loading/empty/error/capability-missing); keyboard + ARIA; light/dark + 3 presets checked.

## 6. Output format for review comments

```
### Summary            (1–2 sentences + overall quality)
### Critical issues    | # | File:Line | Issue | Severity |
### Suggestions        | # | File:Line | Suggestion | Category |
### What looks good
### Verdict            Approve / Request changes / Needs discussion
```

## 7. Review SLAs and approvals

First response ≤ 2 working days; PRs ≤ 400 changed lines preferred (split otherwise); two approvals for `internal/privd`, `internal/priv`, `cmd/yubeos-priv`, `packaging/` and `docs/SECURITY.md`; authors never merge their own PRs on those paths.

## 8. 1.0 review pass (2026-12-07)

Scope: `cmd/yubeos-priv`, `cmd/yubeos-userd`, `internal/priv`, `internal/privd`, `internal/pty`, plus the peers that
feed them (`internal/api`, `internal/health`). This is an author's self-review against §1–§5, not the independent
review the release gate asks for; it is recorded so the findings are visible and fixed rather than assumed away.

| # | Where | Finding | Severity | Status |
|---|---|---|---|---|
| F-1 | `internal/privd/compose_lifecycle.go` | `compose.lifecycle` decoded its params with `json.Unmarshal` while every other method uses strict `Decode`: unknown fields were accepted silently | 🟠 Should fix | **Fixed**: strict `Decode[lifecycleInput]`, unknown field answers `invalid-params` |
| F-2 | `internal/privd/compose_lifecycle.go` | The add-on directory was checked with a prefix test **before** resolving symlinks, so a directory inside `/var/lib/yubeos/addons` swapped for a symlink to `/etc` would have made root run `docker compose` on a file outside the managed tree | 🟠 Should fix | **Fixed**: `resolveAddonDir` resolves the path and requires the result to stay under the base with the add-on id as its base name; `compose_lifecycle_test.go` covers parent escape, base directory, symlink escape and symlink alias |
| F-3 | `packaging/systemd/*.service`, `docs/SECURITY.md` §4.2 | The document claimed every tool is resolved to an absolute path at start-up, while the helper runs `zpool`, `docker`, `testparm`, … by name through `PATH`. Behaviour was safe only because systemd's default `PATH` is root-owned and ordered | 🟡 Suggestion (doc/code mismatch) | **Fixed**: both units now pin `Environment=PATH=/usr/sbin:/usr/bin:/sbin:/bin`; the document describes the real mechanism |
| F-4 | `internal/privd` | The helper does not receive or verify a step-up ticket; a compromised daemon can call any allow-listed method without one | 🟠 Should fix | **Accepted and documented** ([SECURITY §4.3](../SECURITY.md#43-step-up-confirmation-for-destructive-operations)); an end-to-end ticket is post-1.0 hardening. Not a regression: the method list and argument rebuilding are what bound the damage |

Checked and found sound: peer-credential check before dispatch (unauthorised uid dropped without a reply),
root-only methods refused for the daemon uid, per-class timeouts and a connection cap, panic recovery, argv rebuilt
from validated intents with no shell, `--`/option-injection refusal in the renderers, `openat2 RESOLVE_NO_SYMLINKS`
for snapshot restore, fd passing closed on every error path, hostile-input suite green under `-tags hostile`.
The account service (`yubeos-userd`) has a fixed argv, a closed set of operations, its own AppArmor profile and a
socket reachable only by root and the daemon uid.
