# Security

Status: **Accepted (v0.1 spec)** · Reporting vulnerabilities: see [§10](#10-vulnerability-disclosure)

## 1. Assets and adversaries

| Asset | Why it matters |
|---|---|
| Data on pools/datasets | Primary purpose of the machine |
| Root on the host | Control plane compromise = total compromise |
| Credentials (Linux accounts, 2FA secrets, API tokens) | Lateral movement |
| Add-on containers and their data | Frequently internet-facing, third-party code |

| Adversary | Capability assumed |
|---|---|
| A1 — Network attacker, unauthenticated (LAN, or the **internet** when `exposure: remote`) | Network reach to the login; automated credential guessing and stuffing; stolen passwords from other sites |
| A2 — Authenticated low-privilege user | Valid `yubeos-user` session |
| A3 — Malicious / compromised add-on | Code execution inside a container |
| A4 — Malicious web page visited by an admin | CSRF / DNS rebinding / WS hijack attempts |
| A5 — Compromised `yubeosd` | Arbitrary code as user `yubeos` |
| A6 — Supply chain | Poisoned dependency or release artifact |
| A7 — Device thief / malware on a user's browser | Steals a session cookie or a trusted-device cookie |

Out of scope: physical access to the server, a malicious root user, kernel exploits. Remote exposure is covered by [REMOTE-ACCESS](REMOTE-ACCESS.md).

## 2. Security architecture in one picture

`yubeosd` (network-facing, **unprivileged**) can only ask `yubeos-priv` (root, **no network**) to run a fixed set of typed operations. Compromise of the daemon (A5) must *not* yield arbitrary root execution, only the allow-listed operations — and the destructive subset additionally requires a fresh re-authentication proof the daemon cannot forge ([§4.3](#43-step-up-confirmation-for-destructive-operations)).

## 3. Authentication and sessions

Full specification: [AUTHENTICATION](AUTHENTICATION.md) (credentials, passkeys, TOTP, trusted devices, step-up, lockout) and [REMOTE-ACCESS](REMOTE-ACCESS.md) (exposure modes, TLS, client-IP trust). Summary of the security properties:

- **Identity:** a Yubeos account, optionally backed by one Linux account (`linux_user`, used by the terminal and SMB). Accounts created in Settings → Access own their password in Yubeos; Linux-backed ones keep the OS password. Default `auth.mode: native` — a **separate web password** (Argon2id), so a leaked web password is not a system password. `pam` mode exists for LAN-only installs and is rejected in remote mode.
- **Credential material lives in `yubeos-priv`** (root-owned store), not in the daemon: password verifiers, TOTP secrets, passkey public keys, recovery hashes. The daemon relays. The exception is a Yubeos-only account, whose password is an **argon2id** hash (64 MiB, t=3, p=2) in `yubeos.db`: that file already governs what the account may see, so the hash is the same trust level, and it is never logged or returned by the API.
- **Strong factors:** passkeys (WebAuthn, user verification required) — phishing-resistant and sufficient alone; or password + TOTP / passkey / recovery code. **2FA is mandatory for every non-local origin and for all accounts when `exposure: remote`.**
- **Trusted devices:** opt-in, hashed, rotated on every use with reuse detection, time-limited from the last full 2FA, skip *only* the TOTP prompt after a correct password; never satisfy step-up.
- **Sessions:** 256-bit ID (hash stored), `__Host-` cookie `Secure; HttpOnly; SameSite=Strict`, idle 30 min (15 min for remote origins), absolute 12 h, ID rotation; role/account re-validated continuously. The credential epoch is re-checked at most every 60 s: a **remote** session is revoked when the helper cannot answer, a local-origin session keeps working (TD-023, closed 2026-12-10).
- **CSRF:** `SameSite=Strict` + `X-Yubeos-CSRF` header bound to the session on every non-GET; `Origin` check on all non-GET requests and WebSocket upgrades.
- **Brute force:** per-account soft lockout, per-IP escalating bans (remote origins only), global cool-down, dummy hashing for unknown users, fail2ban-ready logs.
- **API tokens:** `yb_<32 random bytes base64url>`, SHA-256 stored, scoped (`read`, `files`, `admin`), mandatory expiry ≤ 365 d, shown once; creation requires step-up and a token can never satisfy a step-up route. `admin` maps to the admin role and is refused to a non-admin creator; **`read` cannot mutate anything**, and a mutating request needs either `admin` or the route's own scope (`files` for `/files/*`). Scopes are not yet enforced on every mutating route outside `/files/*`, where the admin role already gates them (TD-021).
- **Transport:** TLS 1.2+ (1.3 preferred); self-signed only in LAN mode; ACME/BYO certificate or trusted reverse proxy required for remote; HSTS on every response in remote mode; plain HTTP only redirects.

## 4. Privilege separation

### 4.1 Wire protocol

JSON-RPC 2.0 over a Unix stream socket `/run/yubeos/priv.sock` (mode `0660`, `root:yubeos`), length-prefixed frames (max 1 MiB). The server verifies `SO_PEERCRED` uid == `yubeos`. Each request carries `{reqId, actor, role, method, params}`.

### 4.2 Method allow-list policy

A method exists only if it has: (1) a typed params struct with validation, (2) an entry in `internal/privd/registry.go` declaring `class: read | mutate | destructive`, (3) an audit event definition, (4) a unit test with hostile input (path traversal, option injection, NUL bytes, over-long values).

Rules enforced by the framework, not by each handler:

- Binaries come from a fixed list (`zpool`, `zfs`, `docker`, `testparm`, `exportfs`, `smbpasswd`, `pdbedit`, `virsh`, `journalctl`, `useradd`, the login shell, …) and are executed **by name through a PATH pinned in the unit** (`Environment=PATH=/usr/sbin:/usr/bin:/sbin:/bin`, root-owned directories only), so no user-writable directory can shadow one. The caller never supplies a path or a command.
- Arguments are passed as `[]string`; **never** through a shell; any value starting with `-` that is not an intended flag is rejected (`--` separator where supported).
- Environment is rebuilt from scratch (`PATH`, `LANG=C`); no inherited variables.
- Timeout per class (read 10 s, mutate 120 s, destructive 600 s) and stdout/stderr caps (4 MiB).
- Identifiers (pool names, dataset paths, disk IDs) are validated against strict regexes **and** must exist in a fresh inventory read before use.

`users.create` (create a Linux account for Settings → Access), `users.setrole` (move it between the two Yubeos groups) and `users.remove` (delete an account Yubeos created, with its home) are the methods of a **separate service**, `yubeos-userd` (§4.4, which also answers `system.ping` for `yubeosctl doctor`): `useradd` has to create files in `/etc`, which is exactly what the helper must not be able to do, so account creation got its own small root process instead of a wider profile here.

Methods as built (47): `system.ping`, `logs.journal` (the audit viewer's unit-log tab: `journalctl -u <unit> -n <lines> --no-pager` with the unit from a closed list and the count capped at 2000), `auth.password.{verify,change}`, `auth.epoch.get`, `auth.setup.{create,consume}`, `auth.totp.{begin,confirm,verify,remove}`, `auth.recovery.{verify,regenerate}`, `auth.factors.get`, `rapl.read`, `pty.{spawn,resize,kill}`, `fsworker.spawn`, `shares.{smb,nfs,status}`, `compose.{list,lifecycle}`, `storage.pool.{create,scrub,destroy}`, `storage.dataset.{create,set,rename,destroy}`, `storage.snapshot.{create,destroy,rollback,prune,diff,restore}`, `samba.{setpassword,userstatus}`, `vm.{host,list,create,action,delete,console,console.resize,console.kill}` ([ROADMAP](ROADMAP.md) P5–P9). There are **no** `zfs.*`, `smart.*`, mount or `fsworker.*` methods: reading ZFS state (`zpool list/status`) and SMART (`smartctl`) happens in `yubeosd`, while the write paths (`zpool create/scrub/destroy`, the Samba password tools, libvirt) are rebuilt from a validated intent here, in `yubeos-priv`. The daemon therefore needs no `/dev/zfs` access, and the helper never accepts an argv from the caller.

### 4.3 Step-up confirmation for destructive operations

Destructive class (pool destroy, add-on removal with data) requires **both**:

1. UI typed confirmation (user types the resource name, e.g. the pool name), and
2. a **step-up window**: the user re-verifies with password **and** a second factor (or a passkey with user verification). `POST /auth/stepup` sets `sessions.reauth_until` for 5 minutes and the API middleware (`require(..., stepUp)`, `stepUpIfRemote` for terminals) checks it before the handler runs. Since 2026-12-03 the **password change** (`PUT /auth/password`) is in that set too: the current password alone is no longer enough to replace the credential (TD-019), with the password-only step-up path for accounts that have no second factor. A trusted-device cookie never satisfies step-up ([AUTHENTICATION §7](AUTHENTICATION.md#7-step-up-re-authentication-for-dangerous-actions)). **The helper does not receive or verify a ticket**, so the window protects the HTTP surface but not the helper's own callers: a compromised daemon (A5) can call any allow-listed method without one.

A compromised daemon (A5) cannot read password verifiers, TOTP secrets or recovery hashes (they live in the helper store) and cannot change credentials without the current password. It can, however, use the allow-listed methods directly (shares, compose, PTY, `storage.pool.*`), including pool destruction, because the HTTP step-up window is checked in the daemon and the helper does not receive a ticket; keeping that list small is the remaining hardening step (an end-to-end ticket is not implemented). *Residual risk:* a compromised daemon can capture a password and a TOTP code in transit while a user logs in and use them once within their 30 s validity; mitigated by single-use TOTP steps, the 5-minute step-up window, audit, and passkeys (whose assertions are bound to the origin and challenge and cannot be replayed).

### 4.4 Hardening of the units

`yubeosd.service` (excerpt):

```ini
[Service]
User=yubeos
Group=yubeos
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
SystemCallFilter=@system-service
SystemCallArchitectures=native
UMask=0077
StateDirectory=yubeos
StateDirectoryMode=0750
ConfigurationDirectory=yubeos
# PrivateDevices intentionally omitted: GPU collectors read /dev/nvidia* and the read paths need /dev/zfs
```

`yubeos-priv.service`: runs as root with a **reduced capability bounding set** (`CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_DAC_READ_SEARCH`, `CAP_FOWNER`, `CAP_FSETID`, `CAP_KILL`, `CAP_SETUID`, `CAP_SETGID`, `CAP_SYS_ADMIN`; `CAP_MKNOD`, `CAP_SYS_PTRACE` and `CAP_SYS_RESOURCE` were removed on 2026-12-10 because no code path in the helper uses them (the allow-listed tools still need the host check, TD-022)), `PrivateNetwork=yes` (no network), `RestrictAddressFamilies=AF_UNIX AF_NETLINK AF_INET AF_INET6`, `ProtectSystem=strict` with `ReadWritePaths` for the files it writes, `ProtectHome=yes`, `PrivateTmp=yes`, `SystemCallFilter=@system-service @mount` with a deny list (TD-014 closed, behaviour still unverified under real systemd — TD-022), and `NoNewPrivileges=yes`. **`PrivateDevices=yes` is not set:** a private `/dev` hides `/dev/zfs`, and this helper runs `zpool`/`zfs` for the pool, dataset and snapshot writes; the AppArmor profile limits the reachable nodes (`/dev/zfs`, the PTYs and the disks `zpool` opens).

`yubeos-userd.service` is the account service (`users.create`, `users.setrole`, `users.remove`). It runs as root with the capabilities `useradd`/`usermod`/`userdel` need (`CAP_CHOWN`, `CAP_DAC_OVERRIDE`, `CAP_DAC_READ_SEARCH`, `CAP_FOWNER`, `CAP_FSETID`, `CAP_SETUID`, `CAP_SETGID`), `ProtectSystem=strict` with `ReadWritePaths=/etc` and its own state directory, `ProtectHome=yes`, no network, `NoNewPrivileges=yes`, the `@system-service` syscall filter with the same deny list as the helper, and its own AppArmor profile (`packaging/apparmor/usr.libexec.yubeos.yubeos-userd`). **Why `/etc` is writable here and not in the helper:** creating an account means rewriting `/etc/passwd`, `/etc/group`, `/etc/shadow`, `/etc/gshadow`, `/etc/subuid`/`subgid` and creating the lock and `-` backup entries `useradd` writes next to them, which needs write permission on `/etc` itself — a capability the process that holds password verifiers and second factors must not have. The profile narrows it back to the account files and explicitly denies the classic persistence targets (`ld.so.preload`, `profile.d`, `cron*`, `init.d`, `pam.d`, `sudoers*`, `ssh`, `systemd`, `apt`, `modprobe.d`, `sysctl.d`, `environment`, …), so even a compromised account service cannot turn its `/etc` write into a startup hook. The service is reachable only by root and the daemon uid over `/run/yubeos-userd/users.sock`, its argv is fixed, and it never accepts a command from the caller: the Yubeos groups it passes to `useradd`/`usermod` come from `auth.adminGroup`/`userGroup` in the daemon's configuration file, which it reads at startup, and the request only says whether the account is an administrator. `users.remove` refuses every account whose home is not the managed one, so a mapping to an account made by hand can never turn into a `userdel` of it. It shares its implementation with `yubeosctl user add --linux` (`internal/linuxacct`), so the two entry points cannot create different accounts, and an account it created earlier is reused rather than re-created. **Not verified:** the unit and the profile have never been loaded by a real systemd/AppArmor host, and whether `useradd`'s lock and backup files are all covered by the rules is a VM-lab question (TD-040).

That last setting contradicts the original terminal design: spike S-3 was never run and `pty.spawn` still uses the ADR-0014 fallback, so a shell is a **child of this sandbox**. As shipped it cannot `sudo`, cannot read/write the user's home, and the AppArmor profile additionally denies `/home/**` and `/etc/shadow` ([terminal](modules/terminal.md#6-as-built-notes-phase-3), TD-033). The fix is the planned `systemd-run --pty` transient unit, not a wider profile.

`yubeos-priv.service` writes its own state, the runtime socket directory and, through the generated drop-in `10-yubeos-roots.conf` (`yubeosctl dropin`, run by the package `postinst`), exactly the paths listed in `files.roots` (`ReadWritePaths=-<root>`; `yubeosctl doctor` also warns about any root without groups, because it is reachable by every signed-in user, and about any group name in `files.roots` that `/etc/group` does not have). `yubeosd.service` writes only its state directory and reads inside a root. Without the drop-in, the worker's uploads, renames and deletes fail with a read-only filesystem; the API then answers `409 read-only` with the fix instead of an internal error.

The helper, the account service and the file worker have AppArmor profiles (`packaging/apparmor/usr.libexec.yubeos.yubeos-priv`, `…yubeos-userd`, `…yubeos-fsworker`); `yubeos-priv` transitions into the worker's profile with `px`, and there is **no** profile for `yubeosd`, which relies on its systemd sandbox. The audit log and the unit logs are readable from Settings → Audit log (administrator): `GET /audit` filters and pages the hash-chained rows and recomputes their chain, and `GET /system/logs` reads one unit through `logs.journal`; `yubeosctl audit verify` still checks the whole chain locally.

## 5. Authorization matrix

| Capability | user | admin |
|---|:-:|:-:|
| Dashboard / metrics read | ✔ | ✔ |
| File Explorer (roots and folders the Yubeos access rules grant; `files.roots` groups only for a root without rules; writes refused on `mode: ro` roots) | ✔ (granted paths) | ✔ (every root: the admin owns the machine) |
| Access management (Yubeos groups, members and folder rules) | – | ✔ (+ step-up, audited) |
| Terminal as self (step-up when the session origin is remote) | ✔ (if `terminal.allowUsers`) | ✔ |
| Disk Manager read (disks, pools, datasets) | ✔ | ✔ |
| Pools / datasets / shares mutate | – | ✔ (+ step-up for destructive) |
| Health alerts inbox (`GET /alerts`) | ✔ | ✔ |
| Acknowledge/silence an alert, run a check, notification channel | – | ✔ (+ step-up for the channel) |
| Unit logs (`GET /system/logs`) | – | ✔ |
| Add-ons browse | ✔ | ✔ |
| Add-ons install / remove / configure | – | ✔ |
| Repo-Papers read | ✔ | ✔ |
| Repo-Papers sources & tokens | – | ✔ |
| Appearance (own preferences) | ✔ | ✔ |
| Appearance (global default theme) | – | ✔ |
| Sessions/trusted devices of others | – | – (every caller sees only their own; there is no admin override yet) |
| Remote-access settings, lockdown | – | ✔ (step-up) |

Authorization is enforced in **middleware by route metadata** (`requires: admin|user`), default-deny; handlers never check roles ad hoc.

## 6. Module-specific controls

| Module | Controls |
|---|---|
| Files | **Visibility is filtered per caller** ([Item 7 stage 1](ROADMAP.md)): a root listing Linux groups is served only to an account in one of them, the check runs before any disk access, a hidden root answers `404` (no existence oracle), a failed group lookup fails closed, and `mode: ro` refuses writes server-side. Group names are never returned by the API. **Every operation runs as the caller's mapped Linux account** in `yubeos-fsworker` (stage 3, ADR-0015 addendum; `yubeos-priv` spawns it with `fsworker.spawn` and enters its DAC-only AppArmor profile with `px`), so the kernel enforces that account's permissions inside the root, ZIP download included. A Yubeos-only account with no Linux identity and `--demo` stay in-process under the daemon's account and get the application filter only; a spawn failure is an error, never a silent fallback. Path containment uses `os.Root` (no `..`, absolute paths or symlink escape; symlinks are not followed). Download `Content-Disposition` sanitised; `X-Content-Type-Options: nosniff`; user files are never served inline as HTML (always `attachment`) to prevent stored XSS. |
| Terminal | Authenticated WS, bound to session; the PTY is spawned by the helper with the target uid/gid (ADR-0014 fallback, not a systemd transient unit), inside the helper's sandbox, so in a packaged install `sudo` and home access do not work yet (TD-033); audit of open/close; `terminal.recordSessions` writes an asciicast v2 transcript (0600) under `<state-dir>/recordings` and includes keystrokes by design; the playback route (admin, step-up) strips the keystroke events and never accepts a client path. Admin shell ≈ root via sudo — documented, not hidden. |
| Storage | Disk IDs only; dry-run (`zpool create -n`) preview mandatory before create; boot/OS disk and in-use disks are *refused* for wipe/add; destructive ⇒ step-up. A file restored from a snapshot is copied out of `<mountpoint>/.zfs/snapshot/…` with both paths resolved component by component through descriptors opened `O_NOFOLLOW` (`openat2` `RESOLVE_NO_SYMLINKS` on Linux), so no symlink on either side is followed and a directory swapped for one between the check and the open cannot redirect root. |
| Add-ons | Manifest field validation (id/version patterns, relative `compose`, storage mounts, ports, GPU, config keys, permissions) and `compose.yaml` parsed as YAML with a `services` map. **No catalogue signature verification and no image-digest pinning**: `catalogues[].verify` is stored but not enforced, and first-party manifests use mutable tags. `privileged`, `network_mode: host`, `docker.sock`, `/dev` mounts are **blocked unless declared and approved** with a risk dialog (`422`, retry with `acceptPermissions`). **Add-on UIs never share Yubeos' origin or hostname** ([ADR-0018](adr/0018-addon-ui-isolation.md)): isolated subdomain with a scoped ticket, or a direct link on a different hostname; Yubeos cookies are never forwarded. |
| Repo-Papers | Outbound allow-list per source; response size and time caps; all fetched text rendered as escaped text/Markdown-sanitised, never raw HTML; GitHub token read from `0600` file. |
| Appearance | Themes are **data only** (validated JSON; hex/rgb colours, font names, numeric ranges). No custom CSS/JS injection in v1; uploaded fonts validated (woff2 magic, ≤ 2 MB) and served with `font-src 'self'`. |

## 7. Audit

Append-only table `audit_log` (`id, ts, actor, role, ip, reqId, action, target, params(redacted), result, jobId`) mirrored to journald (`SYSLOG_IDENTIFIER=yubeos-audit`). Logged: logins (ok/fail), logout, step-up, every `mutate`/`destructive` privileged call, config changes, token create/revoke, terminal open/close, add-on lifecycle, share changes, and account administration (`user.create|update|password.reset|delete|2fa.reset`) — from the API with the signed-in administrator as actor, and from the console with actor `yubeosctl`, so a promotion or a second-factor reset made by root is as visible as one made in Settings → Access. Secrets/passwords/tokens are never logged. Retention default 365 d. Settings → Audit log (`GET /api/v1/audit`, admin only) filters by `actor`, `action`, `from` and `to`, pages by entry id, recomputes the hash chain over the rows on screen and shows a warning instead of the rows when it does not link; the same page exports as NDJSON or CSV, and the export itself is audited (`audit.export`). The viewer never writes, edits or deletes an entry. The same page reads the recent lines of one Yubeos unit (`GET /api/v1/system/logs`, admin) through `logs.journal`: the unit comes from a closed list, the count is capped and the command is fixed, so the endpoint is a window on journald rather than a shell. Health alerts (`GET /alerts`, admin for every mutation) are audited as `alerts.ack`, `alerts.silence`, `alerts.check`, `settings.notifications` and `settings.smtp`; the webhook URL and the SMTP password are secrets held in the database settings, never returned by an API response, written to the audit log or logged — the page only learns the webhook's host and the mail channel's addresses. The SMTP channel refuses a CRLF/control character in any header value and requires STARTTLS unless implicit TLS or a local relay is chosen. Tamper-evidence: each row stores `prevHash = SHA-256(prevRow)` forming a hash chain; `yubeosctl doctor` verifies it.

## 8. HTTP hardening

```
Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline';
  img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'
X-Content-Type-Options: nosniff
Referrer-Policy: no-referrer
Permissions-Policy: camera=(), microphone=(), geolocation=(), usb=(), serial=(), payment=(), bluetooth=()
Cross-Origin-Opener-Policy: same-origin
Cross-Origin-Resource-Policy: same-origin
Cache-Control: no-store            (API)   |  immutable, hashed filenames (static)
```

In `remote` mode additionally: `Strict-Transport-Security: max-age=31536000; includeSubDomains`.

(`style-src 'unsafe-inline'` is required for runtime theme tokens set via `style` attributes; a nonce-based alternative is tracked in [TECH-DEBT](engineering/TECH-DEBT.md) as TD-001.) Add-on proxy pages use their own, stricter sandbox CSP. DNS-rebinding defence: `Host` header must match configured hostnames/IPs (`server.allowedHosts`).

## 9. Supply chain and release integrity

- Go: `go.sum` pinned, `govulncheck` in CI; npm: lockfile with `npm ci`, `--ignore-scripts`, `npm audit` + Dependabot weekly.
- `make build` uses `-trimpath`. The release workflow writes a CycloneDX SBOM from `go.mod` and `package-lock.json`, `SHA256SUMS`, a checksum-verifying `install.sh` and the `.deb`; the `.deb` is still **unsigned** (no cosign, no signed apt repository, ROADMAP Item 13), so the checksum file is the only integrity check for now.
- GitHub: branch protection, required reviews, signed tags, CodeQL, secret scanning, 2FA mandatory for maintainers.
- Dependency admission criteria: [ADR-0013](adr/0013-dependency-policy.md).

## 10. Vulnerability disclosure

Report privately through GitHub Security Advisories on the repository (`Security → Report a vulnerability`). Acknowledgement within 72 h, triage within 7 days, coordinated disclosure target 90 days. Supported versions: latest minor + previous minor after 1.0. Please do not open public issues for vulnerabilities.

## 11. Residual risks (accepted, documented)

1. An admin with terminal + sudo is root. Yubeos does not pretend otherwise.
2. Self-signed TLS (LAN mode only) trains users to click through warnings; the installer prints the certificate fingerprint and documents ACME/Tailscale-cert alternatives.
3. Docker membership is root-equivalent; therefore Docker access exists only inside `yubeos-priv`.
4. A compromised daemon can read everything the `yubeos` user can (SQLite, session store) — hence short sessions and hashed tokens.
5. A stolen trusted-device cookie **plus** the password lets an attacker skip TOTP until the device expires, is revoked, or reuse is detected ([AUTHENTICATION §5](AUTHENTICATION.md#5-trusted-devices-remember-this-device)). Passkeys avoid this trade-off.
6. Publishing the login page to the internet always carries residual risk from unknown vulnerabilities in the web stack; the overlay-VPN option in [REMOTE-ACCESS](REMOTE-ACCESS.md) removes it.
7. Step-up is enforced by `yubeosd`, not by `yubeos-priv` (§4.3): a compromised daemon skips it for the methods it can call itself.
8. File operations run as the caller's mapped Linux account through `yubeos-fsworker`; a Yubeos-only account with no Linux identity stays in-process under the daemon's account, so such an account gets the application rules but not the kernel check (§6). The two-real-accounts acceptance test is still open.
9. The SMTP password is stored in the daemon database (mode 0600, like the webhook URL): a compromised daemon can read it. It is never returned by the API, audited or logged, and it is a mail relay credential, not an account or host secret.
10. While `yubeos-priv` is down, a session whose origin is **local** keeps working because the credential-epoch check is skipped for it on purpose (a helper restart must not sign out the person at the machine). Remote sessions fail closed and are revoked at the first request. Closed by TD-023 on 2026-12-10; the local-only window is the accepted remainder.
