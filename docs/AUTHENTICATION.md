# Authentication, Second Factors and Trusted Devices

Status: **Accepted (v0.2 spec)** · Supersedes the auth parts of [ADR-0010](adr/0010-auth.md) → [ADR-0016](adr/0016-native-credentials.md) · Related: [REMOTE-ACCESS](REMOTE-ACCESS.md), [SECURITY](SECURITY.md), [API](API.md), [DATA-MODEL](DATA-MODEL.md)

Goal: a login system that is safe to expose to the internet, usable daily (passkeys, "remember this device"), and recoverable without email or third parties.

## 0. Implementation status

| Capability | State |
|---|---|
| Argon2id verifiers + pepper in the helper, calibration, rehash on parameter change, password policy | ✅ implemented, tested |
| Setup links (`yubeosctl user add/reset`), single use, expiry, global throttling | ✅ |
| Login, sessions (hashed IDs, rotation with grace, idle/absolute lifetimes), CSRF + Origin, logout, session list/revoke | ✅ |
| Lockout per account, IP bans (remote), uniform failures, fail2ban log line, audit hash chain | ✅ |
| Origin classification, trusted proxies, `access.allowCidrs`, enrollment-only sessions | ✅ |
| Credential epoch (reset/password change ends sessions within 60 s), role re-validation | ✅ |
| TOTP (RFC 6238, secrets sealed with AES-256-GCM in the helper, replay-proof), recovery codes, login challenge (single use, 5 min, 5 attempts, bound to the browser), enrolment-only → full session upgrade, step-up window (5 min) for TOTP removal and recovery-code regeneration | ✅ implemented, tested end to end |
| TOTP, recovery codes, WebAuthn passkeys, trusted devices, step-up windows | ✅ implemented (see `internal/auth/factors.go`, `devices.go`) |
| API tokens (`read`, `files`, `admin`; 1–365 d; step-up to create; bearer auth) | ✅ implemented; `admin` gives the administrator role and may mutate any route, `files` adds mutating `/files/*` on top of read access, and `read` (or any token without the required scope) is refused on mutations with `403 token-scope`; enforced per route in `internal/api` (TD-021 closed) |
| Global login cool-down, `lockdown`, `yubeosctl doctor --remote`, readiness endpoint | ✅ implemented |
| Built-in ACME | ✅ implemented (`internal/tlsutil/acme.go`): autocert with HTTP-01/TLS-ALPN-01, disk certificate cache, renewal through the 6 h/SIGHUP loop; custom CA with `server.tls.acmeDirectory`; unit-tested against a test CA (TD-013 closed), not yet issued on a public domain |
| HIBP breached-password check | ✅ implemented when `auth.breachCheck: true` (`internal/auth/breach.go`): k-anonymity lookup of the first 5 SHA-1 hex characters with only the suffix compared locally, fail-open on network errors, enforced on setup and password change (`422 breached-password`); tested with a fake HIBP server |
| Login, setup/enrolment and Security pages, theme editor, i18n en/it | ✅ implemented (step-up and enrollment-only sessions are covered by HTTP-flow tests) |

Password change requires the **current password** and, when a second factor is enrolled, a fresh step-up window (TD-019 closed); accounts without a factor keep the password-only path. Other sensitive actions use the second-factor step-up window.

## 1. Concepts

| Term | Meaning |
|---|---|
| **Account** | A Yubeos web account **linked to exactly one Linux account** (uid). The Linux account decides what the user can do on the machine (file permissions, terminal identity); Yubeos decides who may use the web UI. |
| **Role** | `admin` if the Linux account is in group `yubeos-admin`, `user` if in `yubeos-user`. No group ⇒ cannot sign in. Evaluated at every login and every 5 minutes for live sessions. |
| **Factor** | Something proving identity: *password* (knowledge), *passkey* (possession + biometric/PIN), *TOTP code* (possession), *recovery code* (one-time fallback). |
| **Session** | Server-side login state in a cookie, short-lived. |
| **Trusted device** | A browser that completed 2FA and was explicitly remembered: it may skip the **TOTP prompt** (never the password) for a limited time. |
| **Step-up** | A fresh re-verification (password + second factor) required for dangerous actions. |

## 2. Why not simply "log in with the Linux password"?

`auth.mode: pam` (Linux password via PAM) is **not implemented and is rejected by config validation** (TD-037 closed): `native` is the only accepted mode, because an internet-reachable login that checks real system passwords would turn a web brute-force into a system compromise. With `native`:

- The web password is **separate from the Linux password** (an attacker who phishes or guesses it still cannot SSH in or `sudo`).
- Passkeys and TOTP can be attached to the account (not possible with PAM alone).
- Password hashing parameters, lockout and rate limiting are under Yubeos' control.


## 3. Credential storage and verification

**Principle:** secret credential material is stored and verified by the root helper `yubeos-priv`, not by the network-facing daemon. The daemon relays requests and never holds password verifiers or TOTP secrets at rest, so a compromised daemon cannot dump or forge them ([SECURITY §4.3](SECURITY.md#43-step-up-confirmation-for-destructive-operations)). The exception is **passkeys**: their public keys live in the daemon database (public material only) and assertions are verified there; the helper holds the secrets (password verifiers, TOTP secrets, recovery hashes).

| Material | Where | Format |
|---|---|---|
| Password verifier | helper store `/var/lib/yubeos-priv/credentials.db` (root, `0600`) | **Argon2id**, `m=64 MiB, t=3, p=2`, 16-byte random salt, 32-byte output; parameters calibrated at install to ≥ 250 ms on the host (never below m=19 MiB, t=2) and re-hashed on login when parameters change; optional server-side pepper in `/var/lib/yubeos-priv/pepper.key` |
| TOTP secret | helper store (`totp`) | 160-bit secret, AES-256-GCM encrypted with a key derived from `/var/lib/yubeos-priv/pepper.key`; the highest accepted time step is stored for replay protection |
| Passkey public keys | daemon SQLite (`passkeys`, migration `0002`) | credential ID, public key (uncompressed P-256), signature counter, label, RP ID, flagged flag; public material only |
| Recovery codes | helper store (`recovery_codes`) | shown once, stored as HMAC-SHA256(pepper, normalised code), single use |
| Sessions, trusted devices, throttling counters | daemon SQLite (`yubeos.db`) | hashed identifiers (SHA-256 of 256-bit random tokens) |

The helper exposes the credential-side `auth.*` methods: `auth.password.verify|change`, `auth.epoch.get`, `auth.setup.create|consume`, `auth.totp.begin|confirm|verify|remove`, `auth.recovery.verify|regenerate`, `auth.factors.get`. There is no `auth.webauthn.*` method (assertions are verified in the daemon) and no `auth.stepup.issue`: the step-up window is a session field, see §7. The helper also rate-limits its own methods (defence in depth).

**Password policy:** minimum 12 characters (no composition rules), maximum 1 024, must differ from the username, checked against an embedded denylist of ~180 common stems expanded over 20 suffixes and numbers (entries of at least 12 characters; a few leet spellings are listed explicitly, there is no algorithmic leet expansion). When `auth.breachCheck` is enabled, the password is checked against Have I Been Pwned with k-anonymity (`internal/auth/breach.go`: only the 5-character SHA-1 prefix is sent, the suffix is compared locally; a network error lets the password through and logs the failure). A breached password is refused with `422 breached-password` on setup and password change. Unicode NFKC-normalised before hashing. Changing the password revokes all sessions except the current one, and all trusted devices.

**No user enumeration:** unknown usernames run a dummy Argon2id verification, identical response bodies and similar timing, identical lockout behaviour.

## 4. Login flows

```
                 ┌─────────────── passkey (usernameless, userVerification=required) ───────────────┐
                 │                                                                                    ▼
Browser ── username+password ─▶ [lockout / rate-limit checks] ─▶ password OK?
                                                              │ yes
                         trusted-device cookie valid for this user? ── yes ─▶ SESSION
                                                              │ no
                                    second factor required? ── no (policy none/admins & non-admin, local origin) ─▶ SESSION
                                                              │ yes
                                  202 {methods:[webauthn,totp,recovery], challengeId}
                                                              │
                          passkey assertion │ TOTP code │ recovery code ─▶ OK ─▶ [optional "trust this device"] ─▶ SESSION
```

1. **Passkey as sole factor** (`auth.allowPasskeyAsSoleFactor: true`, default): a passkey assertion with user verification (PIN/biometric) satisfies both factors. It is the **recommended** way to sign in: phishing-resistant, no password typed, works from phone/laptop/security key.
2. **Password + second factor**: the password is verified first; the second factor is a passkey (as 2FA), a TOTP code, or a recovery code.
3. **Challenge** (`challengeId`) is single-use, bound to the user-agent family, expires after 5 minutes and allows 5 attempts. The client IP prefix is recorded and mismatches are logged and raise the risk score, but are **not** enforced (mobile networks legitimately change IP mid-login).
4. **2FA policy** (`auth.require2fa`): `none` (not recommended), `admins` (default), `all`. In addition **always**, regardless of this setting:
   - any login from a **non-local origin** requires a second factor ([REMOTE-ACCESS §4](REMOTE-ACCESS.md#4-origin-classification-and-policy));
   - when `server.exposure: remote`, `auth.require2fa` must be `all` (config validation).
5. **Enrollment rule:** a user who must have 2FA but has none can sign in **only from a local origin** and is forced into an enrollment wizard (passkey and/or TOTP + recovery codes) before getting a working session. From a non-local origin the login is refused with `enrollment-required-local`.

### 4.1 TOTP

RFC 6238 SHA-1, 6 digits, 30 s period (maximum compatibility with Google Authenticator, Aegis, Bitwarden, 1Password…), ±1 step window, each time step accepted once (replay-proof), enrollment via `otpauth://` QR + manual key, active only after a confirming code. Recovery codes are issued at confirmation and regenerated (invalidating old ones) on demand with step-up.

### 4.2 Passkeys (WebAuthn)

- Relying Party ID = configured public hostname (`server.allowedHosts[0]`; in LAN mode the hostname used at enrollment — documented caveat: passkeys are bound to the hostname, so changing it requires re-enrollment).
- `userVerification: required`, `residentKey: preferred`, attestation `none`, algorithms ES256/EdDSA/RS256, sign-counter regression ⇒ credential flagged and login refused + audit alert.
- Multiple passkeys per account (labelled, listable, revocable, each with last-used time).
- Requires HTTPS with a name browsers accept (secure context); not available on a bare IP with a self-signed cert — another reason `remote` mode needs a real certificate.

## 5. Trusted devices ("remember this device")

After a successful second factor the user may tick **"Trust this device"**.

| Aspect | Design |
|---|---|
| Token | 256-bit random, cookie `__Host-yubeos_device` (`Secure; HttpOnly; SameSite=Strict; Path=/`, `Max-Age = trustedDeviceDays`). Server stores only `SHA-256(token)`. |
| Lifetime | `auth.trustedDeviceDays` (default **30**, max 90, `0` disables the feature) measured from the **last full second-factor verification** — a trusted device never renews itself: after N days the second factor is asked again. |
| What it skips | **Only the TOTP prompt** of a normal login, and **only after the password (or passkey) succeeded**. It never replaces the password, never satisfies step-up, never applies to first logins from a new account, never applies to recovery/credential changes. |
| Rotation | The token is **rotated on every use** (a fresh 256-bit value; only hashes are stored). The previous value stays valid for a **30 s grace window** so the parallel requests of one page load do not fail. After that window, presenting an already-rotated token signals theft or cloning: that device record and all sessions from it are revoked, an `auth.device.reuse` audit event and a warning are written, and a full 2FA is demanded. Measured 2026-12-10: replay at 31 s answered `202` and the session opened through the rotated value answered `401`. Earlier drafts promised a 24 h test window; the hash is kept, but it is accepted only for 30 s. |
| Binding | Record keeps user-agent family + major version and OS; a big change (browser family/OS) invalidates trust. Not bound to IP (mobile networks change IPs) but IP/time of every use are recorded. |
| Management | `Settings → Security → Devices`: label (editable), created, last used, last IP, browser/OS, expiry; **revoke one**, **revoke all / sign out everywhere**. Only the caller's own sessions and devices are listed — there is no admin view of another user's devices yet. |
| Notifications | New-device sign-in raises an in-app notice at next login and an audit event (`auth.device.new`); webhook notification (ntfy/Gotify/generic) in v1.1. |
| Reset triggers | Password change, 2FA reset, recovery-code use, role change, Linux account locked/removed ⇒ all trusted devices of that user are revoked. |
| Policy | Trusting a device from a non-local origin is allowed but capped to `min(trustedDeviceDays, 14)` for **admin** accounts (configurable `auth.adminRemoteTrustedDeviceDays`, default 14). |

Threat honesty: if an attacker steals both the cookie (e.g. malware on the device) **and** knows the password, the trusted-device feature lets them skip TOTP. Mitigations: HttpOnly+rotation (reuse detection), short admin cap, step-up for dangerous actions, user-visible device list. Users who do not accept this trade-off set `trustedDeviceDays: 0` or use passkeys (which do not need the feature).

## 6. Sessions

- Cookie `__Host-yubeos_session`, random 256-bit ID (hash stored), `Secure; HttpOnly; SameSite=Strict`.
- Idle timeout 30 min (remote origin: 15 min default, `auth.remoteIdleMinutes`), absolute 12 h; ID rotated at login, at step-up and every 15 min of activity.
- Every request re-checks: session valid, user enabled, Linux account exists and is not locked, role unchanged (cached 60 s).
- WebSockets close when their session ends; `Sign out everywhere` closes all.
- CSRF: `SameSite=Strict` + `X-Yubeos-CSRF` header bound to the session; `Origin` check on all non-GET and on WebSocket upgrades.

## 7. Step-up (re-authentication for dangerous actions)

A **step-up window of 5 minutes** is opened by `POST /auth/stepup` (password **and** a second factor; a passkey with user verification alone also qualifies). Trusted devices do **not** bypass it. The window is stored on the session row (`sessions.reauth_until`, written by the daemon) and enforced by the API middleware on the routes marked `stepUp`, plus `stepUpIfRemote` for terminal access. There is **no helper-verified ticket**: `yubeos-priv` never sees the window, so the check is part of the daemon's trust boundary and a compromised daemon could skip it (accepted residual risk, [SECURITY §4.3](SECURITY.md#43-step-up-confirmation-for-destructive-operations)). An API token can never satisfy a step-up route and receives `403 step-up-required`.

| Action | Step-up |
|---|---|
| Destroy pool/dataset, wipe disk, rollback, delete add-on data | **required** |
| Create/delete API tokens, change password, register/remove passkey or TOTP, regenerate recovery codes, revoke others' sessions | **required** |
| Open a **terminal** when the session origin is non-local (`terminal.requireStepUpWhenRemote`, default true) | **required** |
| Install add-on with elevated permissions, change sharing/exposure settings, change `exposure`/TLS | **required** |
| Normal read/write file operations, dashboard, add-on start/stop | not required |

## 8. Brute-force and abuse protection

| Layer | Rule (defaults, configurable) |
|---|---|
| Per account | exponential delay after failures; **soft lockout** of password logins for `lockoutMinutes` (15) after `lockoutThreshold` (10) consecutive failures. Passkey login and local-origin console recovery are unaffected, so an attacker cannot lock the owner out of passkey sign-in. |
| Per IP | 20 failures / 10 min ⇒ IP banned 1 h (escalating ×2 per repeat, cap 24 h); local origins are never banned. |
| Global | If failures exceed 100 / 10 min across all IPs, login requires a proof-of-work-free "cool-down" (all password logins delayed by 2 s) and an alert is raised. |
| Timing | Constant-time comparisons; dummy hashing for unknown users. |
| Logging | Structured failure lines `yubeos-auth fail user=<u> ip=<ip> reason=<r>` to journald; packaged **fail2ban filter** (`packaging/fail2ban/`) lets the OS firewall drop offenders. |
| Request limits | Body ≤ 4 KiB on auth endpoints; no auth endpoint accepts GET with secrets. |

## 9. Bootstrap, recovery and administration

- **First admin:** on the machine, `sudo yubeosctl user add <linux-user> --admin` prints a **one-time setup link** (valid 1 h, single use, honoured only from a local origin). The user sets a password and enrols a passkey/TOTP in the browser. No default accounts, no default passwords.
- **Add users:** an administrator either runs `sudo yubeosctl user add <linux-user>` (Linux-backed account, setup link with the same constraints) or creates the account in **Settings → Access → Yubeos accounts**, where Yubeos owns the password (§9.1).
- **Lost second factor / password:** no email recovery (smaller remote attack surface). Use recovery codes; otherwise root on the host runs `sudo yubeosctl user reset <user> [--password] [--2fa]`, which issues a new local setup link and revokes sessions and trusted devices. That applies to **Linux-backed** accounts: for an account whose password is stored in Yubeos the command refuses and points to the page, because there is no Linux credential to reset (§9.1).
- **Lost all admins:** same root command; the host console is the root of trust.
- **Account lifecycle:** disabling the account in Settings → Access, or removing the Linux account it is backed by, revokes access within 60 seconds (the resolver cache TTL); existing sessions are revoked when an administrator disables or deletes the account.

## 9.1 Accounts that live in Yubeos

`users_meta` is the source of truth for an account's role, its enable switch and, when Yubeos owns the password, its credential. Two sources coexist:

| `source` | Password checked by | Role decided by | Needs a Linux account |
|---|---|---|---|
| `linux` | `yubeos-priv` against the OS account (unchanged) | the row, seeded from the `yubeos-admin`/`yubeos-user` groups on first login | yes |
| `yubeos` | an **argon2id** hash in `yubeos.db` (64 MiB, t=3, p=2, 16-byte salt, PHC string) | the row | no |

- **First sight.** A Linux account that is not in the table yet is imported on its first successful lookup, with the role its groups give it. An installation that never opens the page therefore behaves exactly as before; afterwards the row wins, so an administrator can promote, demote or disable an account without touching the machine.
- **Yubeos accounts** are created from the page (name, password ≥ 12 characters, role, optional Linux account, or a tick that has Yubeos create it — see the Linux mapping below). They sign in with that password; `yubeos-priv` is not consulted, the credential epoch has nothing to compare and is skipped, and everything else — throttle, bans, second factor, sessions, audit — is the same path.
- **Passwords.** `POST` on the page creates the hash; a user changes their own password from Security, and an administrator resets it from the page (which revokes the account's sessions and trusted devices). A `linux` account's password is refused there with `409 os-managed-account`: it belongs to the operating system (`sudo passwd`).
- **The Linux mapping** (`linux_user`) is optional and names the account the **terminal** and **SMB** run as. Without it the terminal answers `403 linux-identity-required` and the panel explains why; files, dashboard, disks, sharing management, add-ons and Repo-Papers need no Linux account at all, because the access model decides visibility in the daemon. The page can create that account: “Create the Linux account” in the form (or the button on an account that has none) sends `createLinux: true` to `POST /users` / `PATCH /users/{username}`, and the daemon asks **`yubeos-userd`** (`users.create`) to run `useradd` — home directory under `/var/lib/yubeos-userd/homes`, `/bin/bash`, the `yubeos-admin`/`yubeos-user` group chosen from the role, locked password. `sudo yubeosctl user add <account> --linux` runs the same code (`internal/linuxacct`, same argv and same home) from the console and records the mapping in one audited `user.update`; from either place, changing the role of a mapped account also moves its Linux group (`users.setrole`). Either way the account then sets its own **SMB password** in the Sharing page. A name `useradd` refuses comes back as `422 linux-account-refused`, an unreachable service as `502 linux-account-failed`, and nothing is stored in either case; if the account service succeeded and storing the Yubeos account fails, the answer is `500 linux-account-orphaned`, which names the account and says that submitting the form again reuses it; such an account also appears in the page's “Linux accounts without a Yubeos account” card, where it can be mapped or removed. A role change that could not move the Linux group answers `502 linux-group-failed` and leaves the role stored.
- **`yubeosctl`** reads the row first: on a `yubeos` account it never mints a setup link (the credential it would write is not the one checked) and never touches a Linux password. `sudo yubeosctl user add <account> --admin` sets the role in `users_meta` — the one change the CLI can make to such an account; `user add` without `--admin` and `user reset` explain that the password lives in the page and do nothing. `user reset <account> --2fa` still removes TOTP, passkeys and trusted devices. `user add <account> --linux` adds the Linux account such an account lacks and writes the mapping next to the role (see the Linux mapping above). Every change the CLI makes is written to the audit log as `user.update` or `user.2fa.reset` with actor `yubeosctl` (and `via: yubeosctl` in the parameters), next to the entries the page writes for the same operations. Linux-backed accounts keep the historical behaviour.
- **Lock-out guards:** an administrator cannot disable, demote or delete their own account, and the installation always keeps one enabled administrator.
- **API:** `GET/POST /users`, `PATCH/DELETE /users/{username}`, `PUT /users/{username}/password` (administrator, step-up, audited as `user.create|update|delete|password.reset`). `createLinux` on the two account routes is the only way to get a Linux account created without a shell; the creation itself happens in `yubeos-userd`, a dedicated root service ([SECURITY §4.4](SECURITY.md#44-hardening-of-the-units)).

## 10. Audit events

`auth.login.ok|fail|denied`, `auth.2fa.ok|fail`, `auth.passkey.register|remove|counter-regression`, `auth.totp.enroll|confirm|remove`, `auth.recovery.use|regenerate`, `auth.device.new|reuse|revoke`, `auth.session.revoke`, `auth.stepup.ok|fail`, `auth.password.change`, `auth.lockout`, `auth.ipban`, `auth.setup-link.create|consume`, account administration `user.create|update|password.reset|delete|2fa.reset` — written by the API with the caller as actor, or by `yubeosctl` with actor `yubeosctl` when the change is made on the machine. Each carries user, IP, user-agent family, request ID, origin class (local/remote), and result; never secrets.

## 11. Acceptance criteria (Phase 1b–1c)

1. Unit/integration tests for every row of §4–§8, including: replayed TOTP code rejected; reused rotated device token revokes the device; passkey counter regression refused; unknown-user vs wrong-password responses indistinguishable (body, status, timing within noise); lockout does not affect passkey login; step-up not satisfied by trusted device.
2. Argon2id calibration test on a low-power target (≤ 300 ms login on a 2-core NAS CPU) and hostile-input suite for every `auth.*` RPC method.
3. With `exposure: remote`, a user without 2FA cannot obtain a session from a non-local address (test via forged trusted-proxy headers from an untrusted peer ⇒ header ignored).
4. Fuzzing of WebAuthn and TOTP request parsing; no panic, bounded memory.
5. Manual security review of the whole flow with [CODE-REVIEW](engineering/CODE-REVIEW.md) §1 before tagging `v0.1.0`.

### 11.1 Acceptance run 2026-12-10 (userland lab)

Real binaries, fresh state: `yubeosd` and `yubeos-priv` as the same unprivileged user (`--allow-uid`), real SQLite and a
real HTTPS listener on `127.0.0.1:18443` with a self-signed certificate; `lockoutThreshold=3`, `lockoutMinutes=1`,
`require2fa=all`. **Not a packaged install:** no root, systemd, AppArmor or WebAuthn-capable browser. Minting a setup
link needs root by design (`auth.setup.create` answers `method requires a root caller` to the unprivileged
`yubeosctl`), so the links were minted by the same helper code with uid 0. Every status below is what the daemon
returned to a real request.

| Item | Result |
|---|---|
| Setup link | weak password `422` (`password must be at least 12 characters`); password equal to the username `422`; valid `204`; second use `400 invalid-setup-link`; a link with a 1-minute TTL used after 61 s `400`; from a **remote** origin `403 local-origin-required`, and the same link still worked locally afterwards; the token appears in no daemon or helper log |
| Lockout, ban, cool-down | 3 failures → `401` each, then the correct password `429` with `Retry-After: 60`; another account answered `401`; after 61 s the same login `200`. IP ban (remote only): 20 failures from `203.0.113.9` → `403 ip-banned` with `Retry-After: 3598`; loopback unaffected; a different remote address was not banned. Global cool-down: 31 failures in the window → login took `2.28 s` and one alert was logged |
| CSRF / Origin | POST with a valid cookie and no `X-Yubeos-CSRF` → `403 csrf`; with the header and `Origin: https://evil.example` → `403`; with the header and its own origin → `204`; GET with a foreign `Origin` → `200`; WebSocket upgrade with a foreign `Origin` → `403` (`request Origin "evil.example" is not authorized for Host …`), its own origin → `101` |
| Step-up | pool destroy, snapshot rollback, add-on removal and system restore → `403 step-up-required`; after `POST /auth/stepup` with password + TOTP → the same routes ran (`422`/`400`/`502`/`400`). An admin API token on the step-up routes → `403 step-up-required` |
| API tokens | `read` token on `POST /files/mkdir` → `403 token-scope`; `files` token: `GET /files/roots` `200`, `POST /files/mkdir` `422` (scope passed, path rejected), `POST /storage/snapshots/rollback` `403`; admin token on a step-up route `403`; a `user`-role account asking for an `admin` token after a password step-up → `403`; revoke → `204`, then `401`; a token whose expiry was moved into the past → `401` |
| TOTP, recovery codes | enrol + confirm, login challenge, replay of the same TOTP step → `401`; first recovery code `200`, second use `401`, 9 codes left |
| Trusted device | `trustDevice:true` set the cookie; the next login with it answered `200` with `factors:["password","device"]` and rotated the value; replaying the old value at 31 s → `202`, the session opened through the rotated value → `401`, and `auth.device.reuse` plus a warning were written. Inside the 30 s grace the old value is accepted on purpose (see §5) |
| Passkeys, hardware key | **deferred**: no WebAuthn-capable browser in this sandbox (Chromium cannot start — missing system libraries, no root to install them), no Firefox/Safari and no hardware key |
| Hostname change / RP ID | **deferred** with the passkey rows; the behaviour is the one in §4.2 (RP ID = request host, stored per passkey) |
| Argon2id login, 2 vCPU | correct password `0.169 / 0.186 / 0.219 s`; wrong password `0.133 / 0.135 / 0.159 s`; unknown user `0.144 / 0.206 / 0.212 s` — under the 300 ms target |

Against the five criteria of §11: criterion 1 is covered by the unit and HTTP tests plus the rows above (new:
`internal/auth/epoch_test.go`); criterion 2 is the Argon2id row (hostile-input suite separate, unchanged); criterion 3
is the remote refusal row; criterion 4 (fuzzing) and criterion 5 (the 2026-12-07 review) are unchanged.
