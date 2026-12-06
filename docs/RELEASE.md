# Release checklist (1.0)

The Phase 9 gate from [ROADMAP](ROADMAP.md). Every box must be ticked with the
command or evidence written next to it; a box that cannot be verified on the build machine stays open and is
listed in the release notes as a known limitation.

## 1. Build and package

```bash
make deps          # go mod tidy, npm ci, python tools for the schema checks
make lint          # gofmt, go vet, tsc, eslint, no-raw-colors, JSON/OpenAPI schemas
make test          # Go (race) + web unit tests
make build         # web/dist embedded, dist/yubeosd, dist/yubeos-priv, dist/yubeos-userd, dist/yubeosctl
make deb           # dist/yubeos_<version>_<arch>.deb via dpkg-deb
```

The tagged build runs the same steps in `.github/workflows/release.yml` (tests, `make build`, `make deb`, SBOM and checksums) and publishes the artifacts; the `.deb` is not signed yet, so the checksum in `SHA256SUMS` is the only integrity check until the apt repository and cosign arrive (ROADMAP Item 13).

- [ ] `make lint`, `make test`, `make build` green on the release commit.
- [ ] `make gen` leaves `web/src/lib/api.gen.ts` unchanged (`git diff --exit-code`).
- [ ] `dpkg-deb --info` and `--contents` show the three binaries, both units, sysusers, config (conffile),
      AppArmor profile and changelog.
- [ ] `dpkg -i` on a clean Ubuntu 24.04 and on Debian 13; `apt-get -f install` resolves `Recommends`.
- [ ] Upgrade from every previous pre-release package with `dpkg -i` + `systemctl status yubeosd`.
- [ ] Downgrade path: run `yubeosctl backup --out …` before the upgrade, keep the previous `.deb`; database
      migrations are forward-only, so downgrade restores the pre-upgrade archive (or the pre-migration backup, see
      [DEPLOYMENT](DEPLOYMENT.md)) — record the manual steps used.
- [ ] `apt-get purge` removes units; `/var/lib/yubeos` and `/var/lib/yubeos-priv` are deleted on purge, `/var/lib/yubeos-userd` (home directories of real Linux accounts) is kept on purpose.

## 2. Service hardening

- [ ] `systemd-analyze verify` on both units (no warnings).
- [ ] `systemd-analyze security yubeosd.service`, `… yubeos-priv.service` and `… yubeos-userd.service`; record the exposure scores.
- [ ] `yubeos-priv` and `yubeos-userd` run with exactly the capability set in their units (`getpcaps $(pidof yubeos-priv) $(pidof yubeos-userd)`).
- [ ] Creating an account from Settings → Access works on a host with AppArmor loaded (`journalctl -u yubeos-userd`, `aa-status` shows the profile in enforce mode), and the new account can sign in over SMB after setting its SMB password (TD-040).
- [ ] `SystemCallFilter=@system-service @mount` does not break: PTY spawn, `zfs create/scrub`, `testparm`,
      `exportfs -ra`, `docker compose up/down`. Fix the filter, not the feature.
- [ ] AppArmor profile loads (`aa-status` shows it in enforce mode) and the helper still starts; `dmesg` clean
      after a terminal session, a share apply and a pool scrub.
- [ ] Unprivileged daemon: `ps -o user,cmd -p $(pidof yubeosd)`, cannot read `/var/lib/yubeos-priv`.
- [ ] Secret files are `0600`, database `0640` owned by `yubeos`.

## 3. Functional acceptance (VM lab)

Run the per-phase acceptance lists and paste the date next to each:

- [ ] P1 [AUTHENTICATION §11](AUTHENTICATION.md#11-acceptance-criteria-phase-1b1c) + [REMOTE-ACCESS §9](REMOTE-ACCESS.md#9-test-plan-phase-1d)
- [ ] P2 [dashboard §6](modules/dashboard.md#6-acceptance-criteria-phase-2) (includes soak, TD-031)
- [ ] P3 [terminal §5](modules/terminal.md#5-acceptance-criteria-phase-3) (spike S-3 / TD-033 status recorded)
- [ ] P4 [files §5](modules/files.md#5-acceptance-criteria-phase-4) — two real Linux users
- [ ] P5 [storage §7](modules/storage.md#7-acceptance-criteria) — virtual disks, destroy guard, drift
- [ ] P6 [storage §5](modules/storage.md#5-sharing-local-sharing-in-the-sketch) — Windows and Linux clients
- [ ] P7 [addons §7](modules/addons.md#7-acceptance-criteria-phase-7)
- [ ] P8 [repo-papers §7](modules/repo-papers.md#7-acceptance-criteria-phase-8)

## 4. Load and soak

```bash
./dist/yubeosd --demo --no-tls --listen 127.0.0.1:8443 &   # or the real VM service
SOAK_SECONDS=600 make soak                                # 10 min, 8 workers
```

- [ ] No error responses, p95 < 300 ms on the metrics and file-listing read path.
- [ ] RSS growth < 10 % over the run; open fds return to baseline after the workers stop.
- [ ] One hour with a live dashboard tab and two terminal sessions: no dropped WS without recovery, no goroutine
      growth (`/debug/pprof/goroutine?debug=1` in a debug build).

## 5. Security review

- [ ] [CODE-REVIEW](engineering/CODE-REVIEW.md) pass over the privileged helper (`cmd/yubeos-priv`,
      `internal/privd`, `internal/pty`), with the findings table filled in.
- [ ] Hostile-input suite green (`go test ./internal/privd/... -tags hostile`).
- [ ] Fresh install: setup link single-use, lockout, global cool-down, CSRF/Origin rejection, step-up on every
      destructive route, API token scopes cannot exceed the session role.
- [ ] `docs/SECURITY.md` residual-risk table reviewed; zero open critical/high findings.
- [ ] Tech-debt register: no open item with priority ≥ 40 except the ones explicitly accepted in the release notes
      ([TECH-DEBT](engineering/TECH-DEBT.md)).

## 6. Documentation and release notes

- [ ] [CHANGELOG](../CHANGELOG.md) has the 1.0 section with breaking changes, migrations and known limitations.
- [ ] [ROADMAP](ROADMAP.md) phase status matches reality; every remaining item links a TD id.
- [ ] Screenshots refreshed from the release build (dashboard, files, disks, sharing, repo-papers, add-ons).
- [ ] `install.sh` (release asset) tested against the published `.deb` and its `SHA256SUMS` line.
- [ ] Tag `v1.0.0`; artifacts: `.deb`, `install.sh`, `SHA256SUMS`, `sbom.cdx.json` — the release workflow produces all four.

## Known limitations to state in the 1.0 notes

These are verified gaps, not bugs: they are listed here so the release notes stay honest.

- Add-on UIs are opened as separate origins/direct links; the isolated subdomain reverse proxy needs wildcard
  DNS-01 certificates (ADR-0018, TD-006).
- Terminal sessions use the ADR-0014 fallback spawner unless spike S-3 passes on the target distro (TD-033).
- Session recording (`terminal.recordSessions`) is not implemented.
- `auth.mode: pam` is not implemented (TD-021 was scoped to API tokens only).
- Repo star growth comes from Yubeos' own snapshots, so the first days of a fresh install show "estimated" (TD-008).
- Datasets and snapshots, SMTP/webhook alerts and the kernel-enforced per-user file worker are designed in ROADMAP Items 5, 6 and 7 (stage 2) but not shipped in 1.0. Backup ships as `yubeosctl backup` and a Settings → System download; restore is `yubeosctl restore` only (no `POST /system/restore` yet).
- The audit viewer shows the hash-chained log; unit logs (`journalctl`) stay in the shell.
- The release `.deb` is unsigned and there is no apt repository yet (ROADMAP Item 13).
