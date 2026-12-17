# Release checklist (1.0)

The Phase 9 gate from [ROADMAP](ROADMAP.md). Every box must be ticked with the
command or evidence written next to it; a box that cannot be verified on the build machine stays open and is
listed in the release notes as a known limitation.

**State on 2026-12-10.** The build machine is the cloud sandbox (Debian-family userland, no systemd, no ZFS, no
Samba, no Docker, no libvirt, no AppArmor). The boxes ticked below were executed there and their output is quoted;
the others need the VM lab or a published artifact and stay open on purpose. Ticking a box here means "command run
and output inspected", never "should work".

**Update 2026-12-16.** A-E07 (one API client derived from `api.gen.ts`), A-E10 (labelled row action menu), A-E08 (active language loaded on demand), A-E09 (history prefill for the visible dashboard cards), the documentation/contract review and audit A.17 changed the web client, the OpenAPI document and the docs only; no Go handler changed. The release boxes below keep the evidence recorded on 2026-12-10. The web suite is now 120 tests and the Playwright suite 21 cases, all green on this tree; the initial JS is 118.4 kB gz plus the active language chunk (13.7 kB en / 14.7 kB it). The gate remains open as listed below.

## 1. Build and package

```bash
make deps          # go mod tidy, npm ci, python tools for the schema checks
make lint          # gofmt, go vet, tsc, eslint, no-raw-colors, JSON/OpenAPI schemas
make test          # Go (race) + web unit tests
make build         # web/dist embedded, dist/{yubeosd,yubeos-priv,yubeos-userd,yubeosctl,yubeos-fsworker}
make deb           # dist/yubeos_<version>_<arch>.deb via dpkg-deb
```

The tagged build runs the same steps in `.github/workflows/release.yml` (tests, `make build`, `make deb`, SBOM and checksums) and publishes the artifacts; the `.deb` is not signed yet, so the checksum in `SHA256SUMS` is the only integrity check until the apt repository and cosign arrive (ROADMAP Item 13).

- [x] `make lint`, `make test`, `make build` green on the release commit — 2026-12-07 on `550a936`, re-run
      2026-12-10 with the packaging fixes: `make lint` exit 0 (117 OpenAPI paths, 578 `$ref`s resolved, darwin
      cross-build of `pty`/`terminal`/`fsworker`/`privd`, `tsc`, `eslint`, no-raw-colors), `make test` exit 0 (Go
      `-race` for `./cmd/... ./internal/... ./web ./packaging/...`, all packages `ok`; vitest 84 tests passed),
      `make build` and `make deb` exit 0.
- [x] `make gen` leaves `web/src/lib/api.gen.ts` unchanged (`git diff --exit-code`) — run on the release tree after
      the OpenAPI additions; no diff.
- [x] `dpkg-deb --info` and `--contents` show the four binaries, the three units, sysusers, config (conffile),
      the three AppArmor profiles and changelog — rebuilt 2026-12-10 on `cd952a6` + the packaging fixes:
      `yubeos_0.0.0+cd952a6+dirty_amd64.deb`, 12,910,448 bytes (12.9 MB), `Installed-Size` 40,784 KiB; contents list
      `/usr/bin/{yubeosd,yubeosctl}`,
      `/usr/libexec/yubeos/{yubeos-priv,yubeos-userd,yubeos-fsworker,yubeos-samba-include}`, the three units,
      `sysusers.d`, `tmpfiles.d`, `/etc/yubeos/config.yaml` (conffile, `0640`), the three AppArmor profiles and
      `changelog.gz`; `Info` shows the `Recommends` line. The three profiles parse with Ubuntu 24.04's
      `apparmor_parser -Q` (exit 0).

**Install/upgrade/downgrade/purge (the four boxes below)** were not executed on 2026-12-10: this sandbox has no root,
no systemd and no AppArmor, so `dpkg -i` and `systemctl` cannot run here. The packaging changes are checked by
`dpkg-deb`, `make test` (`packaging/deb/lifecycle_test.go`) and the profile parse above; the real cycle stays open in
the VM lab and is registered as TD-044. The repository also has no tags (`git tag` is empty), so there is no previous
pre-release `.deb` to upgrade from or downgrade to: the upgrade and downgrade boxes need a tagged build first.

- [ ] `dpkg -i` on a clean Ubuntu 24.04 and on Debian 13; `apt-get -f install` resolves `Recommends`. **VM lab.**
- [ ] Upgrade from every previous pre-release package with `dpkg -i` + `systemctl status yubeosd`. **VM lab.**
- [ ] Downgrade path: run `yubeosctl backup --out …` before the upgrade, keep the previous `.deb`; database
      migrations are forward-only, so downgrade restores the pre-upgrade archive (or the pre-migration backup, see
      [DEPLOYMENT](DEPLOYMENT.md)) — record the manual steps used. **VM lab.**
- [ ] `apt-get purge` removes units; `/var/lib/yubeos` and `/var/lib/yubeos-priv` are deleted on purge, `/var/lib/yubeos-userd` (home directories of real Linux accounts) is kept on purpose. **VM lab.**

## 2. Service hardening

All of §2 needs a host with systemd, AppArmor and real ZFS/Samba/Docker: none of it can run in the build machine.
The unit files themselves are covered by `scripts/build-deb.sh` and the package contents above.

**2026-12-10 static pass.** A code-and-unit review found two defects that a live host would hit: `PrivateDevices=yes`
secretly hid `/dev/zfs` from `yubeos-priv` (which runs `zpool`/`zfs`), and the AppArmor profile had no rules for the
Docker Compose plugin, `journalctl`, `exportfs`'s NFS state or the disks `zpool` opens. The unit, the profile and
`docs/SECURITY.md` §4.4 were corrected; `CAP_MKNOD`, `CAP_SYS_PTRACE` and `CAP_SYS_RESOURCE` were removed because no
code path uses them. The boxes below still stay **open**: no command in this list ran on a systemd host (TD-022).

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
      **Partial run 2026-12-10:** [AUTHENTICATION §11.1](AUTHENTICATION.md#111-acceptance-run-2026-12-10-userland-lab)
      and [REMOTE-ACCESS §9.1](REMOTE-ACCESS.md#91-run-2026-12-10-userland-lab-exposure-remote) ran against the real
      binaries with a fresh state. Open: passkeys in Chrome/Firefox/Safari and a hardware key (no WebAuthn-capable
      browser and no key here), the ACME flow (TD-013), a packaged/systemd install (TD-022, TD-044) and the fail2ban
      jail (fail2ban cannot be installed without root).
- [ ] P2 [dashboard §6](modules/dashboard.md#6-acceptance-criteria-phase-2) (includes soak, TD-031)
- [ ] P3 [terminal §5](modules/terminal.md#5-acceptance-criteria-phase-3) (spike S-3 / TD-033 status recorded)
- [ ] P4 [files §5](modules/files.md#5-acceptance-criteria-phase-4) — two real Linux users.
      **Partial run 2026-12-10:** [files §5.1](modules/files.md#51-run-2026-12-10-userland-lab-real-binaries)
      ran the real daemon, helper and file worker with a fresh state: every File Explorer operation and the ZIP
      download went through one worker, a hidden root answered `404` identical to an unknown one, a `mode: ro` root
      refused every write with `403` before the disk, and the p95 of a 10 000-entry listing was `0.062 s` (target
      `< 300 ms`). Open: two distinct Linux accounts in one root, the SMB/NFS agreement (no second Linux account and
      no Samba/NFS mount in this sandbox) and the 20 GB / 100 000-entry runs.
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
- [x] Fresh install — 2026-12-10 against a fresh state with the real binaries (`yubeosd`, `yubeos-priv` as an
      unprivileged user, real SQLite and HTTPS): setup link single-use, expired and refused from a remote origin;
      soft lockout (3 failures → `429 Retry-After: 60`, unlocked at 61 s); IP ban (`403`, `Retry-After: 3598`);
      global cool-down (2.28 s per login and one alert); CSRF/Origin rejection on POST and on the WebSocket; step-up
      required on pool destroy, snapshot rollback, add-on removal and restore, then passed by `POST /auth/stepup`;
      token scopes, role ceiling, revocation and expiry (`AUTHENTICATION §11.1`). **Not** a packaged install: `dpkg`,
      systemd, AppArmor and the browser passkeys stay open under §2, §3 P1 and TD-044.
- [x] `docs/SECURITY.md` residual-risk table reviewed; zero open critical/high findings — reviewed and updated
      2026-12-07 (audit viewer and SMTP added, supply-chain paragraph corrected). The open items are the accepted
      residual risks in §11 (notably TD-033, the terminal sandbox, and TD-022, the unverified systemd/AppArmor
      hardening), none of them a critical/high *finding* with a fix pending in this tree.
- [x] Tech-debt register: no open item with priority ≥ 40 except the ones explicitly accepted in the release notes
      ([TECH-DEBT](engineering/TECH-DEBT.md)) — highest open priority is TD-038 at 35.

## 6. Documentation and release notes

- [x] [CHANGELOG](../CHANGELOG.md) has the 1.0 section with breaking changes, migrations and known limitations —
      updated 2026-12-16 with A-E07 and A-E10 (and the OpenAPI response-contract fixes); earlier entries cover terminal
      session recording, the file worker wired into `/files/*`, SMTP, the Sources panel, `/jobs*` and `/system/restore`.
- [x] [ROADMAP](ROADMAP.md) phase status matches reality; every remaining item links a TD id — updated 2026-12-16 (A.16).
- [ ] Screenshots refreshed from the release build (dashboard, files, disks, sharing, repo-papers, add-ons). **Needs a browser and a running demo build; not captured here.**
- [ ] `install.sh` (release asset) tested against the published `.deb` and its `SHA256SUMS` line. **Needs the
      published release.**
- [ ] Tag `v1.0.0`; artifacts: `.deb`, `install.sh`, `SHA256SUMS`, `sbom.cdx.json` — the release workflow produces all four. **The tag cannot be created from this environment.**

## Known limitations to state in the 1.0 notes

These are verified gaps, not bugs: they are listed here so the release notes stay honest.

- Add-on UIs are opened as separate origins/direct links; the isolated subdomain reverse proxy needs wildcard
  DNS-01 certificates (ADR-0018, TD-006). Catalogue signatures and image-digest pinning are not enforced either.
- Terminal sessions prefer `systemd-run --pty` when the helper runs as root and fall back to the ADR-0014 spawner when `systemd-run` is unavailable; the `systemd-run` path is unit-tested, not yet observed on a real systemd host (TD-033).
- Session recording writes asciicast v2 files under `<state-dir>/recordings` and includes keystrokes by design; the
  admin Recordings panel plays the output events only (the playback route strips keystrokes server-side). Tab titles
  are remembered per browser in `localStorage`, not per account on the server.
- `auth.mode: pam` is rejected by config validation; `native` is the only mode (TD-037 closed).
- File operations, the ZIP download included, run as the signed-in user through `cmd/yubeos-fsworker`, and the
  generated `ReadWritePaths=` drop-in belongs to `yubeos-priv.service`. A Yubeos-only account with no Linux identity
  stays in-process, so it gets the application filter but not the kernel check. The two-account acceptance test in the
  VM lab is still open (RELEASE §3 P4).
- Repo star growth comes from Yubeos' own snapshots, so the first days of a fresh install show "estimated" (TD-008).
- A pool can be created, scrubbed, exported and destroyed from the UI; **replacing a disk and importing an exported
  pool still need a shell** (`zpool replace`, `zpool import`).
- Datasets, snapshots (including file-level restore), ZFS/Samba/Docker write paths, AppArmor and the systemd
  hardening have run only against mocks, fixtures and a fake SMTP server — the VM-lab checklist in §2–§4 is what
  closes them (TD-022, TD-038, TD-040, TD-041).
- The job registry drives the snapshot-policy apply; scrub and pool creation still run synchronously. A restore
  uploaded from Settings → System is applied at the next start, not while the daemon runs.
- The release `.deb` attached to GitHub is unsigned; signing the repository metadata (`packaging/apt/publish.sh`) does not sign the package file itself. No apt repository is hosted or published automatically yet, and the install → upgrade → rollback cycle has not run on Ubuntu 24.04/Debian 13 (ROADMAP Item 13).
- The `.deb` has not been installed, upgraded, downgraded or purged on a systemd host from this environment (TD-044):
  the packaging changes of 2026-12-10 are checked with `dpkg-deb`, the rootless tests and `apparmor_parser -Q` only.
- `apt purge` keeps the `yubeos` system user and the `yubeos-admin`/`yubeos-user` groups (sysusers accounts are not
  removed) and keeps `/var/lib/yubeos-userd` on purpose: remove them by hand if they must be gone.
