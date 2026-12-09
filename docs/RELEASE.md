# Release checklist (1.0)

The Phase 9 gate from [ROADMAP](ROADMAP.md). Every box must be ticked with the
command or evidence written next to it; a box that cannot be verified on the build machine stays open and is
listed in the release notes as a known limitation.

**State on 2026-12-07.** The build machine is the cloud sandbox (Debian-family userland, no systemd, no ZFS, no
Samba, no Docker, no libvirt, no AppArmor). The boxes ticked below were executed there and their output is quoted;
the others need the VM lab or a published artifact and stay open on purpose. Ticking a box here means "command run
and output inspected", never "should work".

## 1. Build and package

```bash
make deps          # go mod tidy, npm ci, python tools for the schema checks
make lint          # gofmt, go vet, tsc, eslint, no-raw-colors, JSON/OpenAPI schemas
make test          # Go (race) + web unit tests
make build         # web/dist embedded, dist/yubeosd, dist/yubeos-priv, dist/yubeos-userd, dist/yubeosctl
make deb           # dist/yubeos_<version>_<arch>.deb via dpkg-deb
```

The tagged build runs the same steps in `.github/workflows/release.yml` (tests, `make build`, `make deb`, SBOM and checksums) and publishes the artifacts; the `.deb` is not signed yet, so the checksum in `SHA256SUMS` is the only integrity check until the apt repository and cosign arrive (ROADMAP Item 13).

- [x] `make lint`, `make test`, `make build` green on the release commit — 2026-12-07 on `550a936`: `make lint`
      exit 0 (108 OpenAPI paths, 522 `$ref`s resolved, darwin cross-build of `pty`/`terminal`/`privd`, `tsc`,
      `eslint`, no-raw-colors), `make test` exit 0 (Go `-race` for `./cmd/... ./internal/... ./web`, 34 packages;
      vitest 24 files / 78 tests), `make build` and `make deb` exit 0.
- [x] `make gen` leaves `web/src/lib/api.gen.ts` unchanged (`git diff --exit-code`) — run on the release tree after
      the OpenAPI additions; no diff.
- [x] `dpkg-deb --info` and `--contents` show the three binaries, both units, sysusers, config (conffile),
      AppArmor profile and changelog — 2026-12-07: `yubeos_0.0.0+…_amd64.deb`, 11.9 MB; contents list
      `/usr/sbin/yubeosd`, `/usr/libexec/yubeos/{yubeos-priv,yubeos-userd,yubeos-samba-include}`,
      `/usr/bin/yubeosctl`, the three units, `sysusers.d`, `tmpfiles.d`, `/etc/yubeos/config.yaml` (conffiles),
      both AppArmor profiles and `changelog.gz`; `Info` shows the `Recommends` line.
- [ ] `dpkg -i` on a clean Ubuntu 24.04 and on Debian 13; `apt-get -f install` resolves `Recommends`. **VM lab.**
- [ ] Upgrade from every previous pre-release package with `dpkg -i` + `systemctl status yubeosd`. **VM lab.**
- [ ] Downgrade path: run `yubeosctl backup --out …` before the upgrade, keep the previous `.deb`; database
      migrations are forward-only, so downgrade restores the pre-upgrade archive (or the pre-migration backup, see
      [DEPLOYMENT](DEPLOYMENT.md)) — record the manual steps used. **VM lab.**
- [ ] `apt-get purge` removes units; `/var/lib/yubeos` and `/var/lib/yubeos-priv` are deleted on purge, `/var/lib/yubeos-userd` (home directories of real Linux accounts) is kept on purpose. **VM lab.**

## 2. Service hardening

All of §2 needs a host with systemd, AppArmor and real ZFS/Samba/Docker: none of it can run in the build machine.
The unit files themselves are covered by `scripts/build-deb.sh` and the package contents above.

- [ ] `systemd-analyze verify` on both units (no warnings). **VM lab.**
- [ ] `systemd-analyze security yubeosd.service`, `… yubeos-priv.service` and `… yubeos-userd.service`; record the exposure scores. **VM lab.**
- [ ] `yubeos-priv` and `yubeos-userd` run with exactly the capability set in their units (`getpcaps $(pidof yubeos-priv) $(pidof yubeos-userd)`). **VM lab.**
- [ ] Creating an account from Settings → Access works on a host with AppArmor loaded (`journalctl -u yubeos-userd`, `aa-status` shows the profile in enforce mode), and the new account can sign in over SMB after setting its SMB password (TD-040). **VM lab.**
- [ ] `SystemCallFilter=@system-service @mount` does not break: PTY spawn, `zfs create/scrub`, `testparm`,
      `exportfs -ra`, `docker compose up/down`. Fix the filter, not the feature. **VM lab.**
- [ ] AppArmor profile loads (`aa-status` shows it in enforce mode) and the helper still starts; `dmesg` clean
      after a terminal session, a share apply and a pool scrub. **VM lab.**
- [ ] Unprivileged daemon: `ps -o user,cmd -p $(pidof yubeosd)`, cannot read `/var/lib/yubeos-priv`. **VM lab.**
- [ ] Secret files are `0600`, database `0640` owned by `yubeos`. **VM lab.**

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

Not run here: the soak needs a stable host for ten minutes and a result worth recording; the sandbox run would not
be representative (no real disks, no ZFS, no dashboard clients).

- [ ] No error responses, p95 < 300 ms on the metrics and file-listing read path.
- [ ] RSS growth < 10 % over the run; open fds return to baseline after the workers stop.
- [ ] One hour with a live dashboard tab and two terminal sessions: no dropped WS without recovery, no goroutine
      growth (`/debug/pprof/goroutine?debug=1` in a debug build).

## 5. Security review

- [x] [CODE-REVIEW](engineering/CODE-REVIEW.md) pass over the privileged helper (`cmd/yubeos-priv`,
      `internal/privd`, `internal/pty`), with the findings table filled in — reviewed 2026-12-07; the table is in
      [CODE-REVIEW §8](engineering/CODE-REVIEW.md#8-10-review-pass-2026-12-07). Four findings, two fixed in the
      same tree (loose JSON decoding in `compose.lifecycle`, symlinked add-on directory accepted), one doc/code
      mismatch fixed by pinning `PATH` in the units, one accepted and documented (helper does not verify step-up).
- [x] Hostile-input suite green (`go test ./internal/privd/... -tags hostile`) — 2026-12-07: `ok` for `privd`,
      `privd/credstore`, `privd/hw`.
- [ ] Fresh install: setup link single-use, lockout, global cool-down, CSRF/Origin rejection, step-up on every
      destructive route, API token scopes cannot exceed the session role. The flows are covered by unit/HTTP tests
      (`internal/api/*_test.go`, `test/e2e/auth-smoke.sh`), but a fresh install means the VM lab.
- [x] `docs/SECURITY.md` residual-risk table reviewed; zero open critical/high findings — reviewed and updated
      2026-12-07 (audit viewer and SMTP added, supply-chain paragraph corrected). The open items are the accepted
      residual risks in §11 (notably TD-039, file operations as the daemon account, and TD-033, the terminal
      sandbox), none of them a critical/high *finding* with a fix pending in this tree.
- [x] Tech-debt register: no open item with priority ≥ 40 except the ones explicitly accepted in the release notes
      ([TECH-DEBT](engineering/TECH-DEBT.md)) — highest open priority is TD-038 at 35.

## 6. Documentation and release notes

- [x] [CHANGELOG](../CHANGELOG.md) has the 1.0 section with breaking changes, migrations and known limitations —
      updated 2026-12-08 (terminal session recording, `cmd/yubeos-fsworker` + `fsworker.spawn` delivered but not yet
      wired into `/files/*`; previously: SMTP channel, Sources panel, `/jobs*` and `/system/restore` served, snapshot
      file restore implemented).
- [x] [ROADMAP](ROADMAP.md) phase status matches reality; every remaining item links a TD id — updated 2026-12-07.
- [ ] Screenshots refreshed from the release build (dashboard, files, disks, sharing, repo-papers, add-ons). **Needs a browser and a running demo build; not captured here.**
- [ ] `install.sh` (release asset) tested against the published `.deb` and its `SHA256SUMS` line. **Needs the
      published release.**
- [ ] Tag `v1.0.0`; artifacts: `.deb`, `install.sh`, `SHA256SUMS`, `sbom.cdx.json` — the release workflow produces all four. **The tag cannot be created from this environment.**

## Known limitations to state in the 1.0 notes

These are verified gaps, not bugs: they are listed here so the release notes stay honest.

- Add-on UIs are opened as separate origins/direct links; the isolated subdomain reverse proxy needs wildcard
  DNS-01 certificates (ADR-0018, TD-006). Catalogue signatures and image-digest pinning are not enforced either.
- Terminal sessions use the ADR-0014 fallback spawner unless spike S-3 passes on the target distro (TD-033).
- Session recording writes asciicast v2 files under `<state-dir>/recordings` and includes keystrokes; Yubeos has no
  playback page (use `asciinema play`) and tab titles still live only in the browser (TD-034 residual).
- `auth.mode: pam` is not implemented (TD-037).
- File operations run as the signed-in user through `cmd/yubeos-fsworker`, and the generated `ReadWritePaths=`
  drop-in now belongs to `yubeos-priv.service`; the ZIP **download** still reads as the daemon account (TD-042), and
  the two-account acceptance test in the VM lab is still open (TD-039).
- Repo star growth comes from Yubeos' own snapshots, so the first days of a fresh install show "estimated" (TD-008).
- A pool can be created, scrubbed, exported and destroyed from the UI; **replacing a disk and importing an exported
  pool still need a shell** (`zpool replace`, `zpool import`).
- Datasets, snapshots (including file-level restore), ZFS/Samba/Docker write paths, AppArmor and the systemd
  hardening have run only against mocks, fixtures and a fake SMTP server — the VM-lab checklist in §2–§4 is what
  closes them (TD-022, TD-038, TD-040, TD-041).
- The job registry drives the snapshot-policy apply; scrub and pool creation still run synchronously. A restore
  uploaded from Settings → System is applied at the next start, not while the daemon runs.
- The release `.deb` is unsigned and there is no apt repository yet (ROADMAP Item 13).
