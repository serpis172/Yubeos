# Testing Strategy

## 1. Pyramid

| Layer | Tooling | Scope | Runs |
|---|---|---|---|
| Unit (Go) | `go test -race`, table tests | parsers, ranking, path policy, manifest validation, RBAC, ring buffers | every PR |
| Golden / fixture | captured real outputs under `test/fixtures` | `zpool`, `zfs`, `smartctl`, `lsblk`, `nvidia-smi`, `/proc` files, Samba `testparm` | every PR |
| Contract | 🟦 planned: response validation middleware; today `make check-schemas` only validates the documents | every response/request vs spec | every PR (planned) |
| Unit (UI) | Vitest + Testing Library | hooks, components, theme engine, formatters | every PR |
| Component visual | 🟦 planned (Storybook + Playwright screenshots, TD-011) | components & key pages in `--demo` | every PR (planned) |
| E2E | 🟦 planned Playwright suite (TD-011); Go HTTP-flow tests cover the auth/API paths today | login, dashboard live data, file ops, disk alias, add-on install, theme change | every PR (planned) |
| Integration (real) | VM lab (QEMU); `make vm-test` runs the `-tags vmlab` libvirt/QEMU smoke (create, start, console, stop, delete) on a real host | priv helper, credential store, WebAuthn/TOTP login, remote-mode origin rules, ZFS create/scrub/replace, Samba, terminals, Docker add-ons (the fsworker binary exists but `/files/*` does not use it yet; no ACME) | nightly + before release |
| Security | `govulncheck`, CodeQL (workflow present), `gitleaks` (CI), `npm audit`, `gosec` (planned), ZAP baseline vs demo, hostile-input suites, fuzzing (`go test -fuzz`) on parsers/path/manifest | | PR (static) / nightly (dynamic) |
| Performance | `k6` (API), soak script (metrics/ws), Lighthouse CI | budgets from ARCHITECTURE §1 & UI-DESIGN §6 | nightly |
| Accessibility | axe-core in Playwright | each page × 2 themes | every PR |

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

## 6. Release checklist (excerpt)

Clean install + upgrade tests on Ubuntu 24.04 and Debian 13 · destructive-operation negative tests · 24 h soak (3 dashboards, 2 terminals, 1 upload loop) · SBOM + signatures verified · docs and screenshots refreshed · CHANGELOG complete.
