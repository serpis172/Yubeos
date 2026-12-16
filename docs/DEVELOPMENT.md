# Development Guide

## 1. Prerequisites

| Tool | Version | Notes |
|---|---|---|
| Go | ≥ 1.26 (`go.mod` declares `go 1.26.0`; CI reads the Go version from `go.mod`) | `yubeosd`, `yubeos-priv`, `yubeos-userd`, `yubeos-fsworker` and `yubeosctl` are pure Go by default; `yubeos-priv` only needs cgo with the optional LAN-only `pam` build tag (`libpam0g-dev`) |
| Node.js | ≥ 22 LTS | + `npm` (lockfile enforced) |
| make, git | any | |
| Docker | optional | only to test add-ons for real |
| QEMU/KVM or Multipass/Lima | optional | VM lab for storage/terminal/priv integration tests |

## 2. Develop on any machine, including Windows + WSL2

The whole product runs in **demo mode** with mock hardware — no root, ZFS, GPU or Docker needed:

```bash
git clone https://github.com/serpis172/Yubeos && cd Yubeos
make deps            # go mod download + npm ci
make demo            # builds the UI, then runs yubeosd --demo on https://127.0.0.1:8443 (loopback only; self-signed cert: accept the warning)
make dev             # backend (plain HTTP, 127.0.0.1:8443) + Vite HMR on http://localhost:5173
```

WSL2 specifics: work inside the Linux filesystem (`~/src`, not `/mnt/c`) for file-watcher speed; WSL2 has no ZFS kernel module and no SMART/GPU passthrough, so storage/GPU/power UIs use mocks there. Real-hardware behaviour is verified in the VM lab (§4) and nightly CI.

### 2.1 First build on a networked machine

`go.mod` and `go.sum` are committed. Run `make deps` once: it runs `go mod tidy`, `npm ci` in `web/` and installs the Python tools used by the schema checks (`jsonschema`, `pyyaml`). After that `make lint test` is the full local check, and `make e2e` adds the root-only auth smoke.

## 3. Make targets

| Target | Does |
|---|---|
| `make dev` | demo backend (plain HTTP on loopback) + Vite HMR, both stopped with Ctrl-C |
| `make demo` | everything mocked, deterministic |
| `make test` | `go test -race ./cmd/... ./internal/... ./web ./packaging/...` + `npm test` (the web suite, 120 tests, is about 10 s: `pool: "vmThreads"` in `web/vite.config.ts`) |
| `make lint` | `gofmt`, `go vet`, `tsc --noEmit`, ESLint (with `eslint-plugin-jsx-a11y`), `no-raw-colors`, the i18n key gate, OpenAPI + JSON-Schema validation and the darwin cross-build of the helper/terminal packages |
| `make cross-build` | builds `internal/pty`, `internal/terminal` and `internal/privd` for darwin, so their non-Linux stubs (`pty_other.go`, `spawn_other.go`, `peercred_other.go`, `snapshot_restore_other.go`, …) are type-checked against their call sites; part of `make lint` |
| `make gen` | regenerate the TypeScript client (`web/src/lib/api.gen.ts`) from `api/openapi.yaml` |
| `make build` | embeds `web/dist` and builds static binaries into `dist/` |
| `make deb` | builds `dist/yubeos_<version>_<arch>.deb` with `scripts/build-deb.sh` (needs `dpkg-deb`; see [RELEASE](RELEASE.md)) |
| `make size` | builds the web UI, then fails when the initial chunk is over 150 kB gzip or a lazy chunk over 400 kB (`scripts/check-bundle.mjs`, the same check the `web` job runs) |
| `make e2e` | `make build`, then runs `test/e2e/auth-smoke.sh` against the real binaries (needs root; creates test users — use the VM lab or a container) |
| `make vm-test` | VM-lab smoke of the real libvirt/QEMU path: creates a domain, waits for it, opens and kills the serial console, stops and deletes it (needs root, libvirt, KVM and `/dev/kvm`; skips otherwise) |
| `make docs` | runs `make status-check`, then the offline link/anchor check with `lychee` |

## 4. VM lab

`test/vm/` contains a cloud-init + Multipass/QEMU recipe creating an Ubuntu 24.04 VM with **6 virtual disks** (for ZFS layouts), Samba, Docker, a second Linux user, and `yubeos` installed from the freshly built `.deb`. Fixture capture script `test/tools/capture-fixtures.sh` stores raw outputs of `zpool`, `zfs`, `smartctl -j`, `lsblk -J`, `nvidia-smi` into `test/fixtures/<tool>/<version>/…` (sanitised: serials replaced).

`make vm-test` runs the tagged smoke test `internal/privd/vm_smoke_test.go` (`-tags vmlab`): it drives the real
`vm.*` handlers in-process as root and creates a throw-away domain with a qcow2 disk, waits for `running`, opens,
resizes and kills the serial console, then stops and deletes the domain and checks that its disks are gone. It skips
when `virsh`, `qemu-img`, libvirt or `/dev/kvm` are missing, so it is safe to call on any machine. Two host-side
prerequisites matter in the lab:

- **libvirt's own AppArmor profile** (Ubuntu/Debian) allows QEMU to read disks under `/var/lib/libvirt/images` only.
  A domain whose disk lives in `/var/lib/yubeos/vms` starts only after adding that path to
  `/etc/apparmor.d/local/abstractions/libvirt-qemu` (`/var/lib/yubeos/vms/** rwk,` and `/var/lib/yubeos/isos/** r,`)
  and reloading the profile — the same applies to a production install.
- The `yubeos` daemon talks to `qemu:///system`; in the lab the helper runs as root and the socket is readable.

## 5. Conventions

**Go:** `gofmt`/`goimports`, `internal/` layering (modules must not import each other — only `events`, `jobs`, `priv`, `db`, `audit`); errors wrapped with `%w`; `context.Context` first param; no globals except `slog`; tables-driven tests; `-race` always; interfaces defined where *consumed*; no `init()` side effects.
**TypeScript:** strict mode, no `any` (lint error), feature folders, hooks per query, small components (200 lines is a guideline, not a lint rule), no default exports except routes.
**Commits/PRs:** Conventional Commits; PR template asks for contract changes, security impact, test evidence, screenshots (demo mode, light+dark).
**Docs:** any user-visible change updates the relevant doc in the same PR, **including the [tutorial](tutorial/README.md)** (flip a feature badge from 🟦 to ✅ when its phase ships and retake affected screenshots in demo mode, see [tutorial/img](tutorial/img/README.md)); ADR for decisions that are expensive to reverse (template in [adr/README](adr/README.md)).
**Dependencies:** [ADR-0013](adr/0013-dependency-policy.md).

## 6. Adding a feature (the vertical-slice checklist)

1. Update `api/openapi.yaml`, `docs/DATA-MODEL.md`, schemas; add a migration.
2. Add provider interface + **mock** implementation + fixtures.
3. Implement repository, service, handlers; authorisation metadata on routes; audit events; privileged method (if any) with hostile-input tests.
4. `make gen`; build UI against `--demo`; i18n keys (`en`, `it`); a11y + states (loading/empty/error/capability-missing).
5. Real provider; capture fixtures; VM integration test.
6. Docs + changelog entry; self-review with [CODE-REVIEW](engineering/CODE-REVIEW.md).

## 7. Debugging

`yubeosd --log-level=debug`; `GET /system/info` shows detected capabilities/provider choices; `yubeosctl doctor` checks permissions, socket, units, DB, audit chain, certificate expiry; `journalctl -u yubeosd -u yubeos-priv -f`.

## 8. Repo hygiene

Branch protection on `main`; required checks: `lint`, `test`, `build`, `openapi`, `schemas`, `codeql`; signed tags `vX.Y.Z`; releases created by CI only (`.github/workflows/release.yml`: `.deb`, CycloneDX SBOM, `SHA256SUMS`, `install.sh`). The apt repository and cosign signatures/attestations are still open (ROADMAP Item 13).
