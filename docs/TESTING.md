# Testing Strategy

## 1. Pyramid

| Layer | Tooling | Scope | Runs |
|---|---|---|---|
| Unit (Go) | `go test -race`, table tests | parsers, ranking, path policy, manifest validation, RBAC, ring buffers | every PR |
| Golden / fixture | captured real outputs under `test/fixtures` | `zpool`, `zfs`, `smartctl`, `lsblk`, `nvidia-smi`, `/proc` files, Samba `testparm` | every PR |
| Contract | `internal/api/contract_test.go` validates the JSON body of every response the fixture produces against `api/openapi.yaml` (paths relative to the `/api/v1` server base, schema of the status code actually returned, `$ref`/`type`/`required`/`properties`/`items`/`enum`/`oneOf`); `make check-schemas` validates the documents themselves | every response vs spec | every PR |
| Unit (UI) | Vitest + Testing Library | hooks, components, theme engine, formatters | every PR |
| Component visual | 🟦 planned (Storybook + Playwright screenshots, TD-011) | components & key pages in `--demo` | every PR (planned) |
| E2E | 🟦 planned Playwright suite (TD-011); Go HTTP-flow tests cover the auth/API paths today | login, dashboard live data, file ops, disk alias, add-on install, theme change | every PR (planned) |
| Integration (real) | VM lab (QEMU); `make vm-test` runs the `-tags vmlab` libvirt/QEMU smoke (create, start, console, stop, delete) on a real host | priv helper, credential store, WebAuthn/TOTP login, remote-mode origin rules, ZFS create/scrub/replace, Samba, terminals, Docker add-ons (`/files/*` runs through the per-user fsworker since 2026-12-09; no ACME) | nightly + before release |
| Security | `govulncheck`, CodeQL (workflow present), `gitleaks` (CI), `npm audit`, `gosec` (planned), ZAP baseline vs demo, hostile-input suites, fuzzing (`go test -fuzz`) on parsers/path/manifest | | PR (static) / nightly (dynamic) |
| Performance | 🟦 planned: `k6` (API) and Lighthouse CI have never run; the soak script (`make soak`) exists and needs the VM lab | budgets from ARCHITECTURE §1 & UI-DESIGN §6 | nightly (planned) |
| Accessibility | 🟦 planned: axe-core in Playwright has never run (A-M11); `eslint-plugin-jsx-a11y` does run in `make lint` | each page × 2 themes | every PR (planned) |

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

Coverage is a signal, not a goal: ≥ 80 % on `internal/{auth,privd,files,storage,addons,repopapers}`, ≥ 70 % overall. These are targets measured with `make test`/`-cover`, not a CI gate yet. **No merge** with failing required checks, new `// TODO` without issue link, or new debt without a TECH-DEBT entry. Flaky test policy: quarantined within 24 h, fixed within a week or deleted.

### 5.1 End-to-end smoke (Playwright)

`web/e2e/smoke.spec.ts` drives the demo daemon through the screens a unit test cannot reach: the dashboard and the command palette, a ZIP upload and extraction, sharing a folder from the explorer, the add-on rollback, the Repo-Papers source switch, the recordings panel, the activity tray and a backup taken from it.

```bash
cd web && npm run build && cd ..
go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443 &
cd web && npm run test:e2e          # YUBEOS_URL overrides the default http://127.0.0.1:8443
```

It needs a running demo with the built UI and a Chromium that Playwright can launch: `npx playwright install chromium` downloads the browser, and `npx playwright install-deps chromium` (root) installs the system libraries. It is a smoke test, not a replacement for the unit tests: each case proves a screen opens and its main action reaches the API. A machine without the system libraries cannot run it (the browser refuses to start); the VM lab runs it as part of the release checklist.

## 6. Release checklist (excerpt)

Clean install + upgrade tests on Ubuntu 24.04 and Debian 13 · destructive-operation negative tests · 24 h soak (3 dashboards, 2 terminals, 1 upload loop) · SBOM + signatures verified · docs and screenshots refreshed · CHANGELOG complete.
