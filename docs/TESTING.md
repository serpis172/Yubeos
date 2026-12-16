# Testing Strategy

## 1. Pyramid

| Layer | Tooling | Scope | Runs |
|---|---|---|---|
| Unit (Go) | `go test -race`, table tests | parsers, ranking, path policy, manifest validation, RBAC, ring buffers | every PR |
| Golden / fixture | captured real outputs under `test/fixtures` | `zpool`, `zfs`, `smartctl`, `lsblk`, `nvidia-smi`, `/proc` files, Samba `testparm` | every PR |
| Contract | `internal/api/contract_test.go` validates the JSON body of the responses the auth fixture produces against `api/openapi.yaml` (paths relative to the `/api/v1` server base, schema of the status code actually returned, `$ref`/`type`/`required`/`properties`/`items`/`enum`/`oneOf`) — **11 responses checked of 18 requested**, not every route yet (A-I17); `make check-schemas` validates the documents themselves | every response vs spec | every PR |
| Unit (UI) | Vitest + Testing Library | hooks, components, theme engine, formatters | every PR |
| Component visual | 🟦 planned (Storybook + Playwright screenshots, TD-011) | components & key pages in `--demo` | every PR (planned) |
| E2E | 🟩 Playwright against a real `yubeosd --demo` with the built UI — 21 cases: 9 smoke (`web/e2e/smoke.spec.ts`, including the active-language-only case), 2 axe scans (`a11y.spec.ts`), 10 keyboard (`keyboard.spec.ts`, including the row action menu and dashboard reorder); the Go auth-flow script covers the API | dashboard and palette, lazy language switch, ZIP upload and extract, folder share, add-on rollback, Repo-Papers sources, recordings, activity tray, row Actions menu | every PR (`web-e2e` job) |
| Integration (real) | VM lab (QEMU); `make vm-test` runs the `-tags vmlab` libvirt/QEMU smoke (create, start, console, stop, delete) on a real host | priv helper, credential store, WebAuthn/TOTP login, remote-mode origin rules, ZFS create/scrub/replace, Samba, terminals, Docker add-ons (`/files/*` runs through the per-user fsworker since 2026-12-09; no ACME) | nightly + before release |
| Security | `govulncheck`, CodeQL (workflow present), `gitleaks` (CI), `npm audit`, `gosec` (planned), ZAP baseline vs demo, hostile-input suites, fuzzing (`go test -fuzz`) on parsers/path/manifest | | PR (static) / nightly (dynamic) |
| Performance | 🟦 planned: `k6` (API) and Lighthouse CI have never run; the soak script (`make soak`) exists and needs the VM lab | budgets from ARCHITECTURE §1 & UI-DESIGN §6 | nightly (planned) |
| Accessibility | 🟩 axe-core 4.14 through Playwright (`web/e2e/a11y.spec.ts`), fails on serious and critical; 9 keyboard cases (`web/e2e/keyboard.spec.ts`: Tab walk of six pages plus the row action menu, a dialog focus trap and the command palette); `eslint-plugin-jsx-a11y` in `make lint` | 14 pages × dark and light preset; files, disks, add-ons, three settings pages | every PR (`web-e2e` job) |

## 2. What must always have tests

- **Privileged methods:** valid case, each validation failure, option-injection (`-x`, `--flag`), NUL byte, over-length, non-existent identifier, wrong role, missing step-up token.
- **Parsers:** golden files from ≥ 2 versions of each tool; unknown/extra fields must not crash (fuzz).
- **Path handling:** traversal, symlink escape, TOCTOU swap, Unicode normalisation, long names.
- **Reconcilers:** idempotency (apply twice = no-op), drift detection, partial failure recovery.
- **Migrations:** upgrade from every previous schema version fixture.
- **Ranking:** deterministic golden outputs for each window; cold-start path.

## 3. Deterministic data

Demo mode and tests use seeded PRNG (`--demo-seed`) and a fake clock interface (`clock.Clock`) injected everywhere time matters (sessions, schedulers, rollups, ranking).

## 4. Test data hygiene

Fixtures are sanitised (serial numbers, WWNs, hostnames, IPs, MACs replaced) by the capture tool; CI rejects fixtures matching real-looking secrets (`gitleaks`).

## 5. Quality gates

Coverage is a signal, not a goal: ≥ 80 % on `internal/{auth,privd,files,storage,addons,repopapers}`, ≥ 70 % overall. `scripts/check-coverage.sh` (`make coverage`, run by the CI `go` job) is a **ratchet**: `coverage-baseline.txt` holds the floor of the total and of the packages it lists, the run fails under it, and a floor only moves up. Today: total **71.6 %**, `internal/auth` **89.7 %**, `internal/api` **66.9 %**, `internal/privd` **73.6 %**, `internal/metrics` 58.0 % (13.8 % before the parser fixtures) — every 1.0 target is met. The lowest packages left are `internal/priv` (22.2 %), `internal/identity` (34 %), `internal/backup` (56.3 %) and `internal/shares` (57 %), which have no target in the gate. **Known proof gaps (ROADMAP A.17):** the contract fixture covers 11 responses, not every route (A-I17); no per-version migration upgrade fixtures exist for versions 0001–0016 (A-I18); the web suite is 120 tests and Playwright 21 cases. **No merge** with failing required checks, new `// TODO` without issue link, or new debt without a TECH-DEBT entry. Flaky test policy: quarantined within 24 h, fixed within a week or deleted.

### 5.1 End-to-end smoke (Playwright)

`web/e2e/smoke.spec.ts` drives the demo daemon through the screens a unit test cannot reach: the dashboard and the command palette, a ZIP upload and extraction, sharing a folder from the explorer, the add-on rollback, the Repo-Papers source switch, the recordings panel, the activity tray and a backup taken from it.

```bash
cd web && npm run build && cd ..
go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443 &
cd web && npm run test:e2e          # YUBEOS_URL overrides the default http://127.0.0.1:8443
```

It needs a running demo with the built UI and a Chromium that Playwright can launch: `npx playwright install chromium` downloads the browser, and `npx playwright install-deps chromium` (root) installs the system libraries. It is a smoke test, not a replacement for the unit tests: each case proves a screen opens and its main action reaches the API. A machine without the system libraries cannot run it (the browser refuses to start).

`npm run test:e2e` runs the whole browser directory: 9 smoke cases, 2 axe scans and 9 keyboard cases, 20 in total (about 34 s on the build machine on 2026-12-16). The new smoke case records script requests: an English session downloads `en-*.js` and no `it-*.js`, then switching language to Italian downloads `it-*.js`. The `web-e2e` CI job does all of this on `ubuntu-24.04`: it builds the UI and the daemon, starts the demo, installs Chromium with `--with-deps` and runs `npm run test:e2e`.

### 5.2 Accessibility scan (axe-core)

`web/e2e/a11y.spec.ts` injects `axe-core` into each page of the demo and fails on every serious or critical finding. It scans 14 pages in the dark preset and in the light one, so a theme change cannot silently break contrast. The spec sets `bypassCSP` only for the injected script: the daemon's `script-src 'self'` refuses an inline script otherwise, and the page under test is still the shipped bundle.

The first axe run (2026-12-13) found 32 findings and closed them: the light preset foreground tokens measured 4.29–4.48:1 on surface-2, the dark preset put a white label on `#0095d5` (3.35:1), the palette button had a label that did not contain its visible text, and two tab strips held buttons that a `tablist` may not contain.

### 5.3 Keyboard and touch targets

`web/e2e/keyboard.spec.ts` covers the manual half of A-17 with the keyboard alone: on `/files`, `/disks`, `/addons`, `/settings/access`, `/settings/security` and `/settings/system` it presses Tab until the focus leaves the document, records every label it landed on, and fails when a visible, enabled control was never reached. The first stop must be the skip link. Three more cases check that a row action menu works with the keyboard alone (`Actions ▾` → focus on `Share this folder`, arrow keys move, Escape closes and returns focus to the trigger), that a dialog keeps the focus inside itself (Tab and Shift+Tab wrap, the first control takes the focus, the opener gets it back) and that the command palette does the same with Escape.

The trap lives in `web/src/lib/useFocusTrap.ts` and its unit test covers both ends of the list and the focus restore; Escape is left to each dialog, so a dialog without a close action stays open. The same pass found the controls below 32 px and they were raised (see the ROADMAP A.12 table).

## 6. Real-host acceptance run (`make lab`)

Some checks cannot run on a build machine: they need root, systemd, real Linux accounts, libvirt, ZFS, Samba or Docker. `test/lab/run-linux.sh` runs all of them on one host and writes a report you can read or send.

```bash
sudo -E bash test/lab/run-linux.sh        # or: make lab
```

It runs inside a **throwaway VM or container**. `make e2e` creates the users `alice`, `bob` and `yubeos`; `LAB_PACKAGE=1` installs and purges the `.deb`. Never run it on a machine whose accounts and packages matter.

| Variable | Default | Meaning |
|---|---|---|
| `LAB_OUT` | `lab-report/<UTC timestamp>` | Report folder (git-ignored) |
| `LAB_SOAK_SECONDS` | `120` | Soak length; `86400` for the 1.0 gate |
| `LAB_PACKAGE` | `0` | `1` also runs the install / reinstall / purge cycle |
| `LAB_URL` | `http://127.0.0.1:8443` | Demo base URL for Playwright and the soak |

**Steps:** schemas, Go build, web build, `go test -race`, web unit tests, lint, the Go auth smoke as root, the libvirt/QEMU smoke, `systemd-analyze verify/security` on both units, `make deb` and (with `LAB_PACKAGE=1`) `test/lab/deb-lifecycle.sh`, the Chromium install, the Playwright suite (smoke, axe, keyboard) against a demo daemon the script starts and stops itself, the soak, and a capability dump (`zpool status`, `aa-status`, tool versions).

**Report:** `report.md` holds a header with the commit, distro, kernel and tool versions, then one row per step with `OK`, `FAIL` or `SKIP`, the duration and the log file. `logs/` holds the raw output of every command, the demo server log included. A step that fails does not stop the run: the value of the report is the whole picture. A skip always names its reason, and a skipped step is not a pass.

The script prints no token and no cookie. The header does record the hostname and the addresses, so read the report before you publish it.

**What it still cannot see:** ACME issuance (needs a public DNS name), the add-on reverse proxy (not built), a real SMB or NFS client on another machine, and the 24 h soak. Those stay manual until the lab runner of [ROADMAP A-01](ROADMAP.md) exists.

## 7. Release checklist (excerpt)

Clean install + upgrade tests on Ubuntu 24.04 and Debian 13 · destructive-operation negative tests · 24 h soak (3 dashboards, 2 terminals, 1 upload loop) · SBOM + signatures verified · docs and screenshots refreshed · CHANGELOG complete.
