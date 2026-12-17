# HTTP API (v1)

Machine-readable contract: [`api/openapi.yaml`](../api/openapi.yaml) (OpenAPI 3.1). This document is the human overview and the status of what `yubeosd` actually serves (verified 2026-12-16). The spec lists only operations `yubeosd` serves, so the generated TypeScript client cannot call a path that answers `404`; designed-but-unrouted endpoints are listed in §3 and deliberately kept out of `openapi.yaml`. WebSocket channels (§4) are also outside the spec.

## 1. Conventions

| Topic | Rule | Status |
|---|---|---|
| Base path | `/api/v1` (breaking change ⇒ `/api/v2`; additive changes are non-breaking) | ✅ |
| Format | JSON (`application/json`), `camelCase` fields, sizes in bytes; most `*At` fields are Unix milliseconds, while file and source dates use RFC 3339 (`format: date-time`) | ✅ |
| Auth | Session cookie `__Host-yubeos_session` + `X-Yubeos-CSRF` (browser) **or** `Authorization: Bearer yb_…` (API tokens, no CSRF needed) | ✅ |
| Tokens vs step-up | An API token can never satisfy a step-up route: it gets `403 step-up-required`. Use an interactive session for destructive actions. | ✅ |
| Errors | RFC 9457 `application/problem+json`; `type` ends with a stable code (`https://yubeos.dev/problems/<code>`); validation details in `errors: [{pointer, message}]` | ✅ |
| IDs | Opaque strings; disks use the stable device ID from `/dev/disk/by-id`; pools use their ZFS name (`{name}` path segment) | ✅ |
| Pagination | Only `GET /files/list` pages (`?limit=&after=`, response `{entries, next}`); every other list returns all items | ✅ files only |
| Sorting/filtering | Per endpoint, not generic: `/files/list?sort=`, `/repopapers/repos|papers?window=&topic=&sort=` | ✅ per endpoint |
| Idempotency | `Idempotency-Key` on POST `/api/v1/*` except `/auth/*`: the first response is kept in memory for 24 h and replayed with `Idempotency-Replayed: true`; the same key with a different body answers `409 idempotency-conflict`; a key shorter than 8 or longer than 128 characters answers `422 validation`; 5xx responses are not cached | ✅ in-memory, single process |
| Async | `GET /jobs*`, `POST /jobs/{id}/cancel`, snapshot-policy apply (`202 {jobId, kind}`) and backups (`202` with a job) use the job registry; the other operations that answer `202` (pool scrub, VM action, add-on action, Repo-Papers refresh, restore) run synchronously inside the request without a `jobId` | ✅ partial |
| Concurrency | Strong `ETag` on GET and `If-Match` on PUT/PATCH/DELETE for `/me/preferences`, `/settings/notifications` and `/settings/smtp`; a stale `If-Match` answers `412 precondition-failed`; the file save path keeps its own ETag | ✅ partial (three JSON resources) |
| Rate limits | Login lockout, per-IP bans and the global cool-down; WebSocket connections (`/ws/metrics`, `/ws/events`) share a cap of 8 per user and 64 total; no generic per-endpoint limiter | ✅ partial |
| Compression | gzip for JSON and the SPA when the client accepts it | ✅ (no brotli) |

Common problem codes: `unauthenticated`(401), `invalid-token`(401), `forbidden`(403), `csrf`(403), `step-up-required`(403), `local-origin-required`(403), `enrollment-required`(403), `enrollment-required-local`(403), `ip-banned`(403), `host-not-allowed`(403), `not-found`(404), `conflict`(409), `plan-expired`(409), `validation`(422), `payload-too-large`(413), `invalid-json`(400), `locked-out`(429), `not-supported`(501), `priv-unavailable`(503), `precondition-failed`(412), `source-failed`/`addon-failed`/`apply-failed`(502).

## 2. Endpoint overview (served today)

### System
| Method | Path | Notes |
|---|---|---|
| GET | `/healthz` | unauthenticated liveness (`{"ok":true}`) — the only public API endpoint (the compiled SPA bundle is also served unauthenticated, with no data in it) |
| GET | `/system/info` | authenticated (any role); host, kernel, OS, uptime, tool versions, capabilities, demoMode |
| GET | `/audit` | admin only; the hash-chained log with `actor`, `action`, `from`, `to`, `cursor`, `limit` and `format=json|ndjson|csv`; the page reports whether the chain of the returned rows still links |
| GET | `/system/logs` | admin only; `unit=yubeosd|yubeos-priv|yubeos-userd`, `lines` 1–2000 (default 200); read through the helper with a fixed `journalctl` argv |
| GET | `/system/export` | admin; streams the same archive `yubeosctl backup` writes (`application/gzip` download) |
| GET | `/jobs` | admin; `state=queued|running|succeeded|failed|cancelled`, `limit` ≤ 200, newest first |
| GET | `/jobs/{id}` | admin; one job with progress, message and error |
| POST | `/jobs/{id}/cancel` | admin; cancels a queued or running job, `409` once it finished |
| POST | `/system/restore` | admin + step-up; multipart `archive` + `typed=restore`; the archive is verified and **queued**, `202`, and applied by the next `yubeosd` start before the database is opened (`409` if it needs a newer schema) |

### Alerts (ROADMAP Item 5)
| Method | Path | Notes |
|---|---|---|
| GET | `/alerts` | any role; `state=open|all`, `limit` ≤ 200; the summary always describes the live inbox |
| POST | `/alerts/check` | admin; evaluate the rules now instead of waiting for the five-minute poll |
| POST | `/alerts/{id}/ack` | admin; `open → acknowledged`, audited as `alerts.ack` |
| POST | `/alerts/{id}/silence` | admin; `{hours}` 1–168 stops delivery only, audited as `alerts.silence` |
| GET | `/settings/notifications` | admin; `{configured, host, minSeverity}` — the URL itself is never returned |
| PUT | `/settings/notifications` | admin + step-up; `{webhookUrl?, minSeverity?}`, `""` disables delivery |
| GET | `/settings/smtp` | admin; `{configured, host, port, from, to, security, minSeverity}` — the password is never returned |
| PUT | `/settings/smtp` | admin + step-up; full channel as above plus optional `{username, password}`; an empty `host` disables mail, an empty `password` keeps the stored one |
| GET | `/settings/alerts/rules` | admin; every alert rule with `enabled`, effective thresholds and defaults, `silencedUntil` (Unix ms, `0` = not silenced) |
| PUT | `/settings/alerts/rules/{rule}` | admin + step-up; `{enabled, warnThreshold, critThreshold, silencedUntil}`; threshold `0` uses the default, silencing stops delivery while the alert stays in the inbox; audited as `alerts.rule` |

Long-running work is registered in `internal/jobs` and visible through `GET /jobs` (§2, System): the registry writes the existing `jobs` table, so a reloaded page follows the same run.

### Auth ([AUTHENTICATION](AUTHENTICATION.md))
| Method | Path | Notes |
|---|---|---|
| POST | `/auth/login` | `{username, password}` → `200` session or `202 {needs2fa, methods[], challengeId, webauthn?}` |
| POST | `/auth/2fa/verify` | `{challengeId, method: totp|recovery, code, trustDevice?}` → session |
| POST | `/auth/webauthn/login/begin` · `/finish` | passkey login (sole factor when allowed) or 2FA step |
| POST | `/auth/logout` | |
| GET | `/auth/me` | `{username, role, csrf, factors, trustedDevice, remoteSession, enrollmentRequired}` |
| POST | `/auth/stepup/begin` · `/auth/stepup` | open a 5-minute step-up window (TOTP, recovery code or passkey; password only when the account has no second factor) |
| GET | `/auth/factors` | TOTP state, passkeys, unused recovery codes, policy requirement |
| PUT | `/auth/password` | requires the current password and, when a second factor is enrolled, a fresh step-up (TD-019 closed); revokes other sessions and trusted devices |
| POST | `/auth/totp/enroll` · `/auth/totp/confirm` · DELETE `/auth/totp` | confirm returns recovery codes once; removal needs step-up |
| POST | `/auth/webauthn/register/begin` · `/finish` · DELETE `/auth/webauthn/{id}` | passkeys; removal needs step-up |
| POST | `/auth/recovery-codes:regenerate` | step-up |
| GET | `/auth/devices` · DELETE `/auth/devices/{id}` · POST `/auth/devices:revokeAll` | sessions and trusted devices of the caller |
| POST | `/auth/setup` | consume a one-time setup link (local origin only); `422 breached-password` when `auth.breachCheck` is on and the HIBP lookup finds the password |
| GET/POST | `/auth/tokens` · DELETE `/auth/tokens/{id}` | API tokens; step-up to create, not to revoke; scopes `read|files|admin` are stored but only `admin` changes the effective role |
| GET | `/security/remote-status` | admin: readiness checklist ([REMOTE-ACCESS §7](REMOTE-ACCESS.md#7-remote-access-readiness-check)) |
| POST | `/security/lockdown` | admin, step-up: `{enabled}` deny all remote-origin requests |

### Metrics
| Method | Path | Notes |
|---|---|---|
| GET | `/metrics/catalog` | series metadata (unit, label, group), devices, provider status |
| GET | `/metrics/snapshot` | latest value of every series, plus `stale` |
| GET | `/metrics/history?series=a,b&range=5m|1h|24h|7d|30d&step=` | ≤ 1 h from the ring, longer ranges from per-minute rollups; `step` in seconds |
| WS | `/ws/metrics?series=…` | first frame = snapshot, then `{t, v:{key:number}}`; `{dropped:n}` for slow clients. `series` = comma list or `prefix.*` (empty = all). Same-origin only; 8 connections per user |
| GET | `/me/preferences` | theme, language, units, temperature unit, custom themes, dashboard card order (`updatedAt: 0` when never saved) |
| PUT | `/me/preferences` | replace them (validated, ≤ 128 KiB; `dashboardLayout` ≤ 40 card ids, no duplicates) |

### Storage
| Method | Path | Notes |
|---|---|---|
| GET | `/storage/capabilities` | backend (`zfs`/`mock`), `zpool`/`smartctl` availability, unsupported actions |
| GET | `/storage/disks` | inventory, derived + user tags, status |
| PUT | `/storage/disks/{id}` | `{alias?, tags?}` (user tags only) |
| GET | `/storage/pools` | topology, health, scan, capacity |
| GET | `/storage/pools/{name}/datasets` | filesystems and volumes of one pool |
| POST | `/storage/pools/plan` | dry-run → `{planId, expiresAt, topology, warnings, commandPreview}`; the plan is bound to the inventory hash and expires after 5 minutes |
| POST | `/storage/pools` | `{planId, name}` (name typed back) + step-up → creates the pool synchronously |
| POST | `/storage/pools/{name}/scrub` | `{op: start|stop}`; returns `202` without a job id |
| POST | `/storage/pools/{name}/export` | `{name}` typed back + step-up; unmounts the pool, data stays on the disks for a later `zpool import`; audited as `storage.pool.export` |
| DELETE | `/storage/pools/{name}?name=<pool>` | destructive: typed name + step-up |
| POST | `/storage/datasets` | admin; `{pool, name, quotaBytes?, compression?}` creates one dataset |
| PATCH | `/storage/datasets` | admin; `{dataset, quotaBytes?, compression?}` |
| DELETE | `/storage/datasets?dataset=&typed=&recursive=` | destructive: the typed dataset name + step-up |
| POST | `/storage/datasets/rename` | admin + step-up; `{from, to, typed}` |
| GET | `/storage/snapshots?dataset=` | newest first; `{name, dataset, snapshot, usedBytes, creation}` |
| POST | `/storage/snapshots` | admin; `{dataset, name}`; an empty name becomes `manual-<timestamp>` |
| POST | `/storage/snapshots/destroy` | destructive: `dataset@snapshot` typed back + step-up |
| POST | `/storage/snapshots/rollback` | destructive: `dataset@snapshot` typed back + step-up; no `-r` |
| GET | `/storage/snapshots/diff?dataset=&snapshot=` | admin; `{kind, path, to?}` per changed path (`added`, `modified`, `removed`, `renamed`), at most 500 |
| POST | `/storage/snapshots/restore-file` | admin + step-up; `{dataset, snapshot, path, typed}` copies one file back from the snapshot; directories need a rollback |
| GET | `/storage/policies` | automatic snapshot retention per dataset |
| PUT | `/storage/policies` | admin + step-up; `{dataset, hourly, daily, weekly}` (0–168 each) |
| DELETE | `/storage/policies?dataset=` | admin + step-up; the snapshots stay |
| POST | `/storage/policies/apply` | admin + step-up; applies every policy now as a job, `202 {jobId, kind}` |
| GET/POST/PUT/DELETE | `/shares[/{id}]` | SMB/NFS definitions; `GET /shares` also returns per-protocol `drift`; updates use `PUT` |
| POST | `/shares/apply` | render, validate (`testparm`/`exportfs`) and reload; returns the new drift |

### Virtual machines
| Method | Path | Notes |
|---|---|---|
| GET | `/vms` | `{items}` of libvirt domains, sorted by name; each has `os`, `gpu`, `disks[]` and live `stats` (`cpuPct`, `memUsedMiB`) |
| GET | `/vms/host` | `{available, reason?, version?, diskDir, isoDir, network, isos[]}`; `available:false` when libvirt is missing, with a reason instead of an error |
| POST | `/vms` | admin: `{name, os?, vcpus, memoryMiB, diskGiB, extraDiskGiB[]?, gpu?, iso?, start?}` → `201`; creates the qcow2 disks and defines the domain |
| POST | `/vms/{name}/action` | admin: `{action: start|shutdown|stop|reboot}` → `202`; `stop` is a forced power-off, `shutdown` is ACPI |
| DELETE | `/vms/{name}?name=<name>` | admin, step-up, typed name: undefines the domain and deletes its disks |
| POST | `/vms/{name}/console` | admin, step-up: opens the serial console → `201 {id}`; the ticket is single-use and expires after 2 minutes |
| WS | `/ws/vms/console/{id}` | attaches to that console; binary frames are TTY bytes, text frames carry `{"t":"resize"}` |

### Files
| Method | Path | Notes |
|---|---|---|
| GET | `/files/roots` | roots visible to the caller: `{id, label, path, readOnly, level}`, filtered by the Yubeos access rules and, for a root without rules, by the Linux groups of `files.roots` |
| GET | `/files/list?root=&path=&limit=&after=&sort=` | `{entries, next}`; `next` is the `after` value for the next page |
| GET | `/files/stat?root=&path=` | single entry |
| GET | `/files/download?root=&path=` | `Range` supported; always `attachment` |
| GET | `/files/content?root=&path=` | one file for the viewer (text, 4 MiB cap, `binary`/`truncated`/`writable` flags) |
| PUT | `/files/content` | atomic save with the `etag` it was opened with (`409 stale` when the file changed) |
| POST | `/files/archive` | `{root, paths[]}` → streamed ZIP (files and directories) |
| PUT | `/files/upload?root=&path=&name=&overwrite=1` | raw streaming body |
| POST | `/files/extract` | `{root, path, dest?, overwrite?}` unpacks a `.zip` that already lives in a root; zip-slip refused, symlinks/devices skipped, 100 000 entries / 64 GiB caps |
| POST | `/files/mkdir` · `/files/rename` · DELETE `/files?root=&path=&recursive=` | mutations |

Every operation runs as the caller's mapped Linux account through `yubeos-fsworker` (started by `yubeos-priv`); a Yubeos-only account with no Linux identity and `--demo` stay in-process under the daemon's account. `files.roots` and the access rules are the boundary (see [files §6](modules/files.md#6-as-built-notes-phase-4)). A root the caller cannot see answers `404`, exactly like a missing one, and a root with `mode: ro` answers `403 root-read-only` on every mutation. With an API token, the `files` scope is required for mutating methods (or `admin`); any scope may read.

### Access (administrator)
| Method | Path | Notes |
|---|---|---|
| GET | `/access` | `{users, groups, roots, rules}`: accounts with their Yubeos groups, the groups with members, every configured root and every rule |
| POST | `/access/groups` | `{name, description}` → `201` group |
| DELETE | `/access/groups/{name}` | removes the group, its memberships and the rules that name it |
| PUT · DELETE | `/access/groups/{name}/members/{user}` | add · remove a member (idempotent add) |
| PUT | `/access/rules` | `{root, path, subjectKind, subject, level}` → the stored rule; `path` empty means the whole root |
| DELETE | `/access/rules/{id}` | removes one rule |
| PUT | `/access/modules` | `{subjectKind, subject, denied[]}`: panels the account or group may not use (`dashboard`, `files`, `disks`, `sharing`, `terminal`, `vms`, `addons`, `repopapers`, `security`, `access`) |
| PUT | `/access/tags` | `{subjectKind, subject, tags[]}`: free-form labels; `noVm`, `noTerminal`, … are shorthands for a denial, `noPool<name>` hides a storage pool |
| GET · POST | `/users` | accounts with role, source, Linux mapping and groups · create `{username, password, role?, linuxUser?, createLinux?}` → `201` (`createLinux` creates the Linux account through `yubeos-userd`, `422` when it is refused, `503` when the service is not configured) |
| PATCH · DELETE | `/users/{username}` | `{role?, enabled?, linuxUser?, createLinux?}` · delete the account and its rows (`409` on self, on the last administrator and on `createLinux` for an account that already has one) |
| PUT | `/users/{username}/password` | `{password}` → `204`; only for Yubeos-owned passwords (`409 os-managed-account` otherwise) |

Every route requires the administrator role and a recent step-up. `level` is `view` (names only), `read` (download, preview, ZIP) or `write` (upload, rename, delete). A rule covers its folder and everything below it; the highest matching rule wins, and a root that has rules is decided by them alone. See [access](modules/access.md).

### Repo-Papers library
| Method | Path | Notes |
|---|---|---|
| GET | `/repopapers/library?q=&tag=&sort=recent\|oldest\|title` | the caller's own items |
| POST | `/repopapers/library` | `{title, url, note?, tags?, kind?}` → `201` item |
| PUT · DELETE | `/repopapers/library/{id}` | rewrite · remove one of the caller's items |

Items are private to the account; another account's id answers `404`.

### Terminal
| Method | Path | Notes |
|---|---|---|
| GET | `/terminal/sessions?all=1` | own sessions; administrators may list every session |
| POST | `/terminal/sessions` | `{cols, rows}` → `201 TerminalSession`; 429 at the per-user limit, 503 when the helper cannot start a shell |
| DELETE | `/terminal/sessions/{id}` | owner (or administrator) kills a session → `204` |
| WS | `/ws/terminal/{id}` | binary PTY bytes + JSON control frames ([protocol](modules/terminal.md#2-wire-protocol-wsterminalid)); remote sessions need a recent step-up |

### Add-ons
| Method | Path | Notes |
|---|---|---|
| GET | `/addons` | installed add-ons with state and a safe open URL (`urlBlocked: "same-host"` when ADR-0018 forbids it) |
| GET | `/addons/catalog` | catalogue entries with `installed`/`state` and per-catalogue errors; no `q`/`category` filtering yet |
| GET | `/addons/store` | the embedded CasaOS app store: every app converted into an add-on, with installed state, ports, mounts, permissions and the apps that cannot be installed (`errors[]`) |
| GET | `/addons/{id}/logs?lines=1..500` | administrator: last container log lines through `compose.logs` (404 no such add-on, 502 Docker refused, 503 no source) |
| POST | `/addons/import` | administrator + step-up: install an add-on from a pasted compose file (same audit as the store) |
| GET | `/addons/store/icon/{id}` | icon of a store app, fetched once and cached by Yubeos instead of the public CDN |
| GET | `/addons/{id}/manifest` | validated manifest (used for the permission preview) |
| POST | `/addons/{id}/action` | `{action: install|start|stop|restart|update|rollback, values, acceptPermissions}`; runs synchronously, `202` on success |
| DELETE | `/addons/{id}?deleteData=1` | step-up; `deleteData=1` also removes volumes |

### Repo-Papers
| Method | Path | Notes |
|---|---|---|
| GET | `/repopapers/repos?window=7d|30d|90d|180d&topic=&sort=` | `{items, updatedAt, state}` |
| GET | `/repopapers/papers?window=&topic=&sort=` | `{items, updatedAt, state}`; the server does not hide `hidden` items, the UI does |
| GET/POST/PUT/DELETE | `/repopapers/topics[/{id}]` | reading is a user role, changes are admin |
| GET/PUT | `/repopapers/state` | per-user `{state}` / `{itemId, state: saved|hidden|read|""}` |
| GET | `/repopapers/sources` | admin: per-source status; the list is GitHub, arXiv and Hugging Face |
| PATCH | `/repopapers/sources` | admin: `{id, enabled}` switches one source on or off (stored in `rp_source_state`; the next refresh skips a disabled source) |
| POST | `/repopapers/refresh` | admin; runs the refresh synchronously and returns `202 {ok, error?, sources}` (`ok:false` with `error` when a source failed) |

### Appearance
The UI stores theme, language, units and custom themes through `/me/preferences` (see above). There is no separate `/appearance/*` API.

## 3. Planned, not served (absent from `openapi.yaml`)

| Method | Path | Status |
|---|---|---|
| GET | `/storage/disks/{id}` · `/storage/disks/{id}/smart` · POST `…/smart/tests` | SMART is embedded in the inventory; no test job |
| GET | `/storage/pools/{name}` · POST `:replace` · `:import` | not implemented |
| POST | `/addons/catalogs/refresh` · GET/POST/DELETE `/addons/catalogs` | not implemented (catalogues come from the config) |
| GET | `/addons/{id}` · POST `/addons` · PATCH `/addons/{id}/config` | not implemented (use `/addons/{id}/action`) |
| GET | `/addons/{id}/logs` (SSE stream) · ANY `/addons/{id}/ui/…` | only a bounded snapshot exists (`?lines=`); no live stream; add-on UIs open on their own origin |
| GET | `/repopapers/items/{id}/score` | not implemented; the score is a field of each item returned by `GET /repopapers/repos` and `/repopapers/papers` |
| GET/PUT | `/appearance/preferences` · `/appearance/defaults` · `/appearance/themes*` · `/appearance/fonts*` | not implemented |
| GET/POST | `/vms/{name}/snapshots` · `/vms/{name}/autostart` | not implemented; the VNC console listens on `127.0.0.1` and is not proxied |

## 4. WebSocket channels

| Path | Purpose | Messages |
|---|---|---|
| `/ws/metrics` | live series | see above |
| `/ws/terminal/{id}` | PTY | see terminal spec |
| `/ws/vms/console/{id}` | VM serial console (ticket from `POST /vms/{name}/console`) | binary TTY bytes; `{"t":"resize","cols","rows"}` from the browser |
| `/ws/events?topics=…` | change events | one `{topic, data}` frame per event, preceded by a `hello` frame that lists the topics; `?topics` accepts `job`, `alert`, `addon` and `drift` (all by default) and an unknown topic is `400`. All four topics are published: `job` on every job state change, `alert` on a check, ack or silence, `addon` on install, start, stop, restart, update, rollback, remove and compose import, and `drift` on every share change or apply with the new drift list. A slow reader gets a dropped-frame notice instead of stalling the daemon |

All four check `Origin`, require a session, ping every 20 s, and cap messages at 1 MiB (terminal output is sent in binary frames).

## 5. Example

```http
POST /api/v1/storage/pools/plan
{ "name": "tank", "layout": "raidz2", "disks": ["wwn-0x5000c500a1b2c3d4", "…"] }

200 { "planId": "pl_9fK…", "expiresAt": "2026-11-29T08:10:00Z",
      "topology": { "vdevs": [ { "type": "raidz2", "disks": [ … ] } ] },
      "warnings": ["Mixed disk sizes: usable capacity limited by the smallest (4 TB)"],
      "commandPreview": "zpool create -o ashift=12 -O compression=lz4 -O atime=off tank raidz2 …" }

POST /api/v1/storage/pools
{ "planId": "pl_9fK…", "name": "tank" }        # X-Yubeos-CSRF + a recent step-up
```

## 6. Contract testing

The TypeScript client is generated from `openapi.yaml` (`web/src/lib/api.gen.ts`); `web/src/lib/client.ts` is the single hand-written facade whose request, response and query types are derived from the generated `paths`/`components["schemas"]`, and `web/src/lib/api.ts` is transport only (fetch, CSRF, `ApiError`, problem documents). `internal/api/contract_test.go` wraps the real router and validates every JSON response the handler suite produces against the response schema of the method, path and status code (`$ref`, `type`, `required`, `properties`, `items`, `additionalProperties: false`, `enum`, `oneOf`/`anyOf`/`allOf`); a negative test drops each required field of `SystemInfo` and expects a failure. `make check-schemas` validates the documents themselves. Hand-written API types are forbidden.
