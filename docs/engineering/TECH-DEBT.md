# Technical Debt Policy and Register

Debt is acceptable only when **deliberate, recorded and scheduled**. Accidental debt found in review becomes a register entry or a fix in the same PR.

## Categories

| Type | Examples |
|---|---|
| Code | duplication, leaky abstractions, magic numbers |
| Architecture | wrong boundaries, premature coupling between modules |
| Test | missing integration coverage, flaky tests |
| Dependency | outdated/unmaintained libs |
| Documentation | stale docs, missing runbooks |
| Infrastructure | manual release steps, missing monitoring |
| Security | accepted residual risks, deferred hardening |

## Scoring

```
Priority = (Impact + Risk) × (6 − Effort)         each 1–5; higher priority = do sooner
```

## Rules

1. Every `// TODO`/`// ponytail:` simplification that cuts a known corner has a register ID and a **ceiling** (the condition under which it must be revisited).
2. Max 10 open items with priority ≥ 40; above that, feature work pauses until under the limit.
3. Each phase ends with a **debt review**: re-score, close or re-plan; ≥ 20 % of P9 capacity is reserved for burn-down.
4. Security-category items are reviewed at every release.
5. Remediation is done alongside feature work in small PRs (`chore(debt): TD-012 …`).

## Register

| ID | Category | Item | Impact | Risk | Effort | Priority | Revisit when / plan |
|---|---|---|:-:|:-:|:-:|:-:|---|
| TD-001 | Security | CSP `style-src 'unsafe-inline'` required by runtime theme tokens | 2 | 3 | 3 | 15 | Move to CSSOM `adoptedStyleSheets`/nonce; before 1.0 |
| TD-002 | Architecture | In-memory 1 h metrics ring; short history lost on restart | 2 | 1 | 2 | 12 | Users request persistent 1 s history |
| TD-003 | Architecture | `nvidia-smi` stream instead of NVML | 2 | 2 | 4 | 8 | Need MIG/sub-second data |
| TD-004 | Security | No custom CSS in themes | 1 | 1 | 3 | 6 | Demand; admin-only + sanitiser |
| TD-005 | Infrastructure | Self-signed TLS default | 3 | 3 | 2 | 24 | ACME wizard post-1.0; installer prints fingerprint |
| TD-006 | Architecture | Isolated-subdomain add-on proxy still needs wildcard cert (DNS-01 ACME planned v1.1); catalogue, manifests and lifecycle landed in Phase 7, LAN users keep the direct-link fallback | 3 | 2 | 4 | 10 | Implement ADR-0018 with DNS-01 after 1.0; direct links audited until then |
| TD-007 | Test | Integration tests need VM (not on GitHub-hosted runners: no ZFS module) | 3 | 3 | 3 | 18 | Self-hosted runner or nightly Lima/QEMU job |
| ~~TD-009~~ | Dependency | ~~Config loader JSON only~~ **Closed 2026-11-14:** YAML + JSON, same strictness | — | — | — | — | done |
| ~~TD-010~~ | Architecture | ~~SQLite layer missing~~ **Closed 2026-11-14:** `internal/db` + migrations (pure-Go driver chosen in `driver.go`; verified here against the C driver, see TD-020) | — | — | — | — | done |
| TD-011 | Test | Frontend has no visual-regression/E2E tests yet (Storybook + Playwright planned) | 2 | 2 | 3 | 12 | Phase 1c, when components stabilise |
| TD-008 | Code | Repo ranking star-growth depends on own snapshots (no public history API) | 3 | 2 | 4 | 10 | Optional aggregate-data bootstrap |
| ~~TD-012~~ | Infrastructure | ~~GitHub Actions pinned by tag, not SHA~~ **Closed 2026-12-06:** every action in `ci.yml`, `codeql.yml` and the new `release.yml` is pinned by commit SHA with the tag in a comment; Dependabot keeps them fresh | — | — | — | — | done |
| TD-013 | Architecture | Built-in ACME not implemented: `tls.mode=acme` is rejected by config validation | 3 | 3 | 3 | 18 | Phase 1d (spike S-5) |
| ~~TD-014~~ | Security | ~~`yubeos-priv.service` has no `SystemCallFilter`~~ **Closed 2026-11-28:** `SystemCallFilter=@system-service @mount` with a deny list, widened capability set and `ReadWritePaths` (P9). Behaviour under real systemd is still unverified here — tracked by TD-022 | — | — | — | — | verify in the VM lab (TD-022) |
| TD-015 | Dependency | `go.mod` declares `go 1.26.0`; CI now reads the version from `go.mod` (it used 1.24 and only worked through toolchain auto-download). README states the same minimum | 2 | 2 | 1 | 20 | Raise to the then-current stable on the first networked build; must keep `go vet`/tests green |
| ~~TD-016~~ | UX | ~~No command palette (`Cmd/Ctrl-K`)~~ **Closed 2026-12-08:** `web/src/shell/CommandPalette.tsx` lists the pages the sidebar shows (same module/role filter), opens with `Ctrl`/`Cmd`+`K` or the top-bar button, and supports arrows and Enter | — | — | — | — | done |
| ~~TD-017~~ | Security | ~~Password denylist is a ~50-entry starter list~~ **Closed 2026-11-28:** `internal/privd/credstore/policy.go` expands ~180 stems over 20 suffixes and numbers, keeps entries of at least 12 characters, lists a few leet spellings explicitly (no algorithmic leet expansion), and the policy runs nfkc + lowercase before lookup | — | — | — | — | extend the stem list when a new breach corpus is vetted |
| ~~TD-018~~ | Security | ~~Global login cool-down not implemented~~ **Closed 2026-11-28:** `Throttle.GlobalCoolDown` (default 100 failures / 10 min, `auth.globalFailureLimit`, `auth.globalFailureWindowMinutes`) applies a 2 s delay to every login while active and logs once a minute | — | — | — | — | tune the defaults with real traffic |
| ~~TD-019~~ | Security | ~~Password change uses the current password as proof instead of a second-factor step-up~~ **Closed 2026-12-03:** `PUT /auth/password` requires a recent step-up when a factor is enrolled (the password-only fallback still applies to accounts without one) and the Security page wraps the call in the step-up dialog | — | — | — | — | done |
| TD-020 | Test | `modernc.org/sqlite` (the shipped driver) could not be fetched in the sandbox; tests there ran on the same SQL through the C driver `mattn/go-sqlite3`. SQL used is standard (WAL, FKs, `VACUUM INTO`) but CI must confirm on the pure-Go driver | 3 | 2 | 1 | 25 | First CI run after `make deps`; fix any dialect difference |
| ~~TD-021~~ | Feature | ~~API tokens not implemented~~ **Closed 2026-11-28:** `internal/auth/tokens.go` (create/list/revoke/authenticate, scopes `read|files|admin`, 1–365 days, bearer auth without CSRF, role derived from scopes and never above the session). **Scopes enforced 2026-12-04** (Item 7 stage 1): `internal/api` refuses a mutating request from a token without `admin` or the route's own scope, so a `read` token can no longer write and `files` covers `/files/*`. `auth.mode: pam` is still unimplemented and tracked as TD-037 | — | — | — | — | — |
| TD-037 | Feature | `auth.mode: pam` is not implemented (config validation refuses it) | 1 | 1 | 4 | 5 | Post-1.0, only if SSO/LDAP is not the better answer |
| TD-032 | UX | Dashboard card order was not persisted (Phase 2d) — **Closed 2026-11-28:** `Preferences.dashboardLayout` (validated, ≤ 40 ids) plus drag-and-drop in the dashboard | — | — | — | — | — |
| TD-031 | Test | No soak/load run has been executed against real hardware; `scripts/soak.sh` exists but only the VM lab can run it for an hour | 3 | 2 | 2 | 22 | Run before tagging 1.0 (docs/RELEASE.md §4) |
| TD-038 | Test | ZFS/Samba/Docker parsers and renderers were validated against fixtures, not a live system: no `zpool`, `exportfs` or `docker compose` ran in the build VM (`testparm`, `smbpasswd` and `pdbedit` since ran against Samba 4.19, see storage.md §9) | 4 | 3 | 3 | 35 | VM-lab acceptance (TD-007) before the 1.0 tag |
| TD-022 | Test | `yubeos-priv` and `yubeosd` units are not validated with `systemd-analyze verify/security` (no systemd in the sandbox) | 3 | 3 | 1 | 24 | Run in the VM lab; adjust capabilities |
| TD-023 | Security | Epoch check fails open when the helper is unreachable (availability over strictness, logged) | 2 | 2 | 2 | 16 | Reconsider with remote mode (fail closed for remote origins) |
| TD-033 | Architecture | Terminal shells use the ADR-0014 fallback (`fork + Credential + setsid + TIOCSCTTY`) because spike S-3 could not run without systemd: no `loginctl` session and no PAM session modules. The packaged helper also sets `NoNewPrivileges=yes` and its AppArmor profile denies `/home/**`, so a shell started by the installed helper cannot use `sudo` or write in the user's home | 2 | 2 | 3 | 16 | Run S-3 in the VM lab, then switch `pty.spawn` to `systemd-run --pty --uid=…` (Phase 3 DoD / TD-014) |
| ~~TD-034~~ | UX | ~~No playback page for terminal recordings~~ **Closed 2026-12-08 (keystrokes still excluded on purpose):** `GET /terminal/recordings` (admin) and `GET /terminal/recordings/{name}` (admin, step-up) serve the header and the output events only, and the Terminal page plays them. Transcripts still include keystrokes on disk (`asciinema play` sees them); the API strips them. Tab names still live only in the browser | 1 | 1 | 1 | 3 | nothing to do for playback; a tab-name store is a separate idea |
| TD-040 | Test | `yubeos-userd` (the account service: unit, AppArmor profile, `users.create`/`users.setrole`/`users.remove`) and the account tools it runs (`useradd`, `usermod`, `userdel`) have never run on a real systemd/AppArmor host: whether `useradd`'s lock and `-` backup entries in `/etc` are all covered by the profile's rules, and whether the package's `ReadWritePaths=/etc` is enough inside `ProtectSystem=strict`, is unverified. The Go side (name validation, argv, home, reuse after a failed save, error mapping, API wiring) is covered by tests | 3 | 3 | 2 | 24 | VM-lab acceptance (TD-007): create an account from the page on Ubuntu 24.04 + AppArmor and sign in with it over SMB |
| TD-041 | Test | SMTP delivery has only been tested against a fake server: no real relay, no STARTTLS with a real certificate and no bounce/`550` handling has been exercised | 2 | 2 | 2 | 16 | VM lab (TD-007): send one alert through the site relay and record delivery plus SPF/DKIM expectations |
| TD-039 | Security | File operations run as the daemon account (`yubeos`), so inside a root the kernel enforces the daemon's permissions, not the caller's. **Reduced 2026-12-04 (stage 1):** `files.roots` roots carry Linux groups and a `mode`, the API filters them per principal before touching the disk, a hidden root answers `404` and a `ro` root refuses writes. **Worker delivered 2026-12-08 (stage 2):** `cmd/yubeos-fsworker` runs as the account, is spawned by `yubeos-priv` as `fsworker.spawn` (credentials + socketpair + `SCM_RIGHTS`), contains paths with `os.Root`, and is unit-tested for escapes; `/files/*` does **not** call it yet, so acceptance criterion 1 of [files §5](../modules/files.md#5-acceptance-criteria-phase-4) stays open — two users in one root, OS permissions inside a root and SMB/NFS agreement still need the switch | 3 | 3 | 2 | 5 | **Wired 2026-12-09 (stage 3):** list/stat/download/upload/mkdir/rename/delete/view/save and ZIP extraction call the worker (`fsworker.spawn`, session reused for a minute), so the kernel enforces the caller's account, and the generated `ReadWritePaths=` drop-in moved to `yubeos-priv.service`; the two-account acceptance test still needs the VM lab; before 1.0 |
| TD-042 | Security | `Archive` (ZIP download) still runs in `yubeosd`, so a ZIP download uses the daemon's account rather than the caller's: a root the access model allows is the only guarantee there, and the worker's kernel check does not cover it. `ExtractZip` moved onto the worker on 2026-12-09 (the daemon reads the archive, the worker writes every member) | 2 | 1 | 1 | 4 | Walk the archive through the worker (`stat`/`open` per member, streamed into the ZIP writer) before claiming kernel enforcement is complete |
| TD-043 | Test | The Playwright smoke suite (`web/e2e/smoke.spec.ts`) could not run in the build VM: Chromium needs system libraries (`libnss3`, `libgbm1`, …) that need root to install. The suite and its config are checked by `tsc`/`eslint` only, so a selector that drifts is caught by the next machine that can run it, not by CI yet | 2 | 2 | 1 | 10 | Add a CI job with `npx playwright install --with-deps chromium`, or run it in the VM lab |
