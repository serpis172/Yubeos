# Module: Add-ons

Route `/addons` (manager + catalogue) · Roles: browse = user/admin, mutate = admin · Backend: `internal/addons` · API: [`/addons/*`](../API.md#add-ons)

The sketch gives each installed add-on its own sidebar entry that opens its UI inside the shell. **Not implemented:** add-ons open as direct links on their own hostname in a new tab (ADR-0018); there is no embedded UI, sidebar entry or `/addons/{id}/ui` proxy (TD-006).

## 1. Concept

An add-on is a **Docker Compose application with a Yubeos manifest** (`addon.yaml`). Yubeos is designed to add what Compose lacks: catalogue, schema-validated configuration form, dataset-backed storage mapping, port-conflict detection, health, lifecycle jobs, sidebar integration and an authenticated reverse proxy. **As built** only the catalogue, manifest validation, the lifecycle actions and the permission confirmation exist (§6c). First-party features may ship as add-ons (e.g. Repo-Papers is *bundled and pre-installed* but built-in, see its spec).

Runtime types: `compose` (v1). `native` (systemd unit) is reserved in the schema, not implemented.

## 2. Manifest (`addon.yaml`) — validated by [`schemas/addon.schema.json`](../../schemas/addon.schema.json)

```yaml
apiVersion: yubeos.dev/v1
kind: Addon
metadata:
  id: jellyfin                    # [a-z0-9-], unique per catalogue
  name: Jellyfin
  version: 10.10.3-1              # add-on package version (not necessarily app version)
  description: Media server
  icon: icon.svg
  categories: [media]
  author: Example
  license: GPL-2.0
  homepage: https://jellyfin.org
spec:
  runtime: compose
  compose: compose.yaml           # relative file in the add-on directory
  ui: { service: jellyfin, port: 8096, path: "/", embed: link, sidebar: true }   # embed: iframe (isolated subdomain only) | link | none
  storage:
    - { name: config, mount: /config, kind: appdata, required: true }
    - { name: media,  mount: /media,  kind: dataset, access: ro, required: false }
  network: { expose: lan, ports: [ { container: 8096, host: auto, proto: tcp } ] }
  resources: { gpu: optional, memoryLimit: 4g }
  permissions: { privileged: false, dockerSocket: false, hostNetwork: false, devices: [] }
  config:                         # rendered as a form; values injected as env/compose variables
    - { key: TZ, type: string, default: "Europe/Rome", label: Timezone }
    - { key: PUBLISHED_URL, type: url, required: false }
  healthcheck: { service: jellyfin, path: /health, intervalSeconds: 30 }
```

## 3. Lifecycle

```
available ─install─▶ installing ─▶ starting ─▶ running ⇄ stopped
                          │            │          │
                          ▼            ▼          ▼
                       failed       unhealthy   updating ─▶ running | rollback
running/stopped ─remove─▶ removing ─▶ removed (data kept unless "delete data" chosen + step-up)
```

All add-on transitions run synchronously inside the HTTP request and are not queued as jobs (the job registry exists for snapshot-policy apply and backups, but add-on handlers do not use it yet). Compose project name `yubeos-<id>`; all objects labelled `dev.yubeos.addon=<id>`, `dev.yubeos.managed=true`. Yubeos only manages objects carrying its labels.

**Install flow:** fetch manifest → schema validate → capability checks (Docker present, GPU runtime if requested) → permission review dialog (admin approves privileged/hostNetwork/devices) → storage resolution (create `appdata` dataset/dir under `/mnt/<pool>/yubeos/addons/<id>/`; bind selected datasets) → port allocation (range 20000–29999 by default; conflict check against `ss -ltn` and other add-ons) → render override file `compose.yubeos.yaml` (labels, limits, ports, bind mounts) → `compose pull` (progress) → `compose up -d` → wait healthy (timeout 5 min) → register sidebar entry.

**As built:** fetch manifest → validate → permission approval → `compose.lifecycle install`. There is no port allocation, dataset creation, health wait, sidebar registration or appdata snapshot.

**Update (designed):** pull new digest → recreate → health check → automatic rollback to the previous image digest. **As built** `update` runs `compose up -d --remove-orphans --force-recreate` and `rollback` re-runs the same command from the installed files: no previous digest is kept, so it is not a real image rollback. Appdata is not snapshotted.

## 4. Catalogue

- A catalogue is a **git repository or HTTPS tarball** with `index.json` (generated in CI) + `addons/<id>/{addon.yaml,compose.yaml,icon,README.md}`.
- Catalogue signatures (minisign/cosign) are **planned, not implemented**: `catalogues[].verify` is validated and stored but never enforced, and catalogues are not badged.
- Refresh on request with ETag caching and a parsed copy in SQLite `addon_catalog`; there is no scheduled daily refresh or refresh endpoint.
- Image-digest pinning and mutable-tag warnings are **not implemented**.

## 5. UI access and isolation ([ADR-0018](../adr/0018-addon-ui-isolation.md))

**As built:** only the direct-link mode exists (`GET /addons` returns a URL on a different hostname, or `urlBlocked: "same-host"`). The isolated-subdomain proxy, the scoped ticket and the WebSocket bridge are not implemented (TD-006); the table below is the design.

Add-on code is untrusted. Its UI is **never served from Yubeos' origin or hostname**:

| Mode | URL | Requirements | Notes |
|---|---|---|---|
| **Isolated subdomain** (preferred; required when `exposure: remote`) | `https://<id>.<addons.baseDomain>` | wildcard DNS + wildcard certificate; `addons.baseDomain` set | `yubeosd` proxies to `127.0.0.1:<hostPort>` after a **single-use, 60 s, add-on-scoped ticket** handoff from the Yubeos session; the add-on hostname gets its own cookie; Yubeos' host-only `__Host-` cookie is never sent to it; WebSocket upgrade supported |
| **Direct link** (LAN fallback) | `http(s)://<other-hostname>:<hostPort>` | the add-on must be reachable under a hostname **different from the one used for Yubeos** (e.g. the server IP) | Cookies are not isolated by port, so Yubeos refuses to build a same-hostname link and shows the alternate address |
| None | — | — | headless add-ons |

Rules for any proxied response: Yubeos cookies/headers are never forwarded upstream; `X-Forwarded-*` added; CSP for the add-on hostname is its own (`frame-ancestors` only the Yubeos origin when `embed: iframe`); an `iframe` embed uses `sandbox="allow-scripts allow-forms allow-popups"` plus `allow-same-origin` **only** because the content lives on a different origin. A test asserts that nothing under Yubeos' hostname serves add-on-controlled HTML.

## 6. Security

Privileged operations go through `yubeos-priv` (`compose.list`, `compose.lifecycle`); `yubeosd` never reaches `docker.sock`. Defaults per container: `no-new-privileges`, `cap_drop: [ALL]` unless the manifest lists required caps, read-only root FS when the manifest says `readOnlyRootfs: true`, memory/CPU limits applied, no `--net=host`, no `--privileged`, no `docker.sock`. Anything beyond defaults is shown to the admin in the install dialog and recorded in the audit log. The review is only honest if the compose file cannot ask for more than the manifest declares, so install runs `CheckCompose` (`internal/addons/composecheck.go`): `privileged`, `network_mode: host`, a `docker.sock` mount, `devices` (each must be listed in `permissions.devices`), and capabilities beyond a short harmless list or weakened `security_opt` (these need `permissions.privileged`) are refused unless declared; host `pid`/`ipc`/`userns`/`uts`/`cgroup`, bind-mounting `/` or a system directory (`/etc`, `/proc`, `/sys`, `/boot`, `/root`, `/run`, `/dev`, …), `include` and `extends` are always refused, and a namespace or `volumes_from` that points at `service:`/`container:` outside this file is refused (a `container:` name resolves against every container on the host, not just the add-on's); `sysctls`, `device_cgroup_rules` and `group_add` widen what a container reaches on the host, so they require `permissions.privileged`, as do weakened security options (`seccomp=unconfined`, `label:disable`, `no-new-privileges:false`).

## 6b. Implemented so far: list and open

The read-only slice ships before the lifecycle (install/update/rollback, ticketed proxy) of Phase 7:

- `yubeos-priv` method `compose.list` (read-only) runs `docker ps` / `docker inspect` for containers labelled `dev.yubeos.managed=true` and groups them by `dev.yubeos.addon`. The daemon never touches `docker.sock`.
- `GET /api/v1/addons` adds a safe URL per ADR-0018: `https://<id>.<addons.baseDomain>` when a base domain is configured, otherwise `http://<server LAN IP>:<published port>` — and only when that host differs from the one used to reach Yubeos (`urlBlocked: "same-host"` otherwise). `embed: none` gets no link.
- The UI opens the URL with `target="_blank" rel="noopener noreferrer"`; no add-on HTML is served from Yubeos' origin. If Docker or the helper is unavailable the list is empty with `unavailable: true`.
- `--demo` returns three mock add-ons.

## 7. Acceptance criteria (Phase 7)

1. Install/stop/start/update/rollback/remove of two reference add-ons (one with UI proxy, one `link`) in VM tests; failure injection (bad image, port taken, unhealthy) leaves the system clean.
2. Removing an add-on never deletes data without the explicit step-up option.
3. Manifest fuzz/negative tests: path traversal in `compose:`, oversized fields, unknown permissions → rejected with precise errors.
4. Dashboard and Files remain responsive during an image pull.

## 6c. Implemented lifecycle and catalogue

- **Manifest (`internal/addons/manifest.go`):** strict YAML decoding (`KnownFields`) plus validation of `apiVersion`/`kind`, id and version patterns, `spec.compose` (relative, no `..`), `ui.embed`/`path`/`port`, storage names/mounts/kinds, network ports and `expose`, `resources.gpu`, `config` keys/types/URLs, `permissions.devices` and `healthcheck.intervalSeconds`. It does **not** check image digests/pinning, does not constrain declared volumes to `/var/lib/yubeos/addons/<id>`, and does not validate the compose file's own content beyond it being YAML with a `services` map.
- **Catalogue (`catalog.go`):** an HTTP `index.json` client with an ETag and a parsed copy cached in SQLite (`addon_catalog`); when a fetch fails the API reports the error per catalogue and serves whatever the cached copy contains. There is no merge with a local directory and **no signature verification** (the `catalogues[].verify` setting is validated but not used).
- **Lifecycle (`lifecycle.go` + `internal/privd/compose_lifecycle.go`):** the helper accepts `install`, `start`, `stop`, `restart`, `update`, `rollback`, `remove`; the compose project directory must resolve inside `/var/lib/yubeos/addons`, `compose.yaml` comes from the catalogue (only `compose.yubeos.yaml` is generated from the manifest) and `docker compose` runs with a fixed argv (no shell). `remove` runs `compose down` without `--volumes` unless `deleteData=1`, and the `DELETE` route always requires step-up. `rollback` currently re-runs `compose up --force-recreate` from the installed files: it is not a real image rollback (no previous digest is kept).
- **Permission review:** the manifest preview lists declared permissions; the first install without `acceptPermissions` is refused with `422` and the UI asks for explicit confirmation before retrying — no add-on gets capabilities from a silent default.
- **API/UI:** `GET /addons/catalog`, `GET /addons/{id}/manifest`, `POST /addons/{id}/action`, `DELETE /addons/{id}?deleteData=`; `/addons` shows installed add-ons with start/stop/remove and the catalogue with install.
- **Not verified here:** Docker is unavailable in the build environment, so the compose argv and state transitions are unit-tested against a fake runner (TD-038). The isolated subdomain proxy is still open (TD-006).

## 8. CasaOS-format app store (implemented 2026-12-08)

Yubeos ships the [CasaOS AppStore](https://github.com/IceWhaleTech/CasaOS-AppStore) — the catalogue behind CasaOS and
ZimaOS — as a browsable store, so the applications a CasaOS user already knows are installable without writing a
manifest by hand.

- **Data.** `scripts/casaos-store` reads every `Apps/<name>/docker-compose.yml` from the CasaOS repository and writes
  `internal/addons/store/casaos.json` (183 apps, ~550 KB, embedded in the binary): the compose file with the
  fifteen-language `x-casaos` metadata blocks removed, plus the normalised English/Italian `title`, `tagline`,
  `description` and `tips`, the icon, thumbnail, screenshots, category, `port_map`, `index`, version and author.
  Regenerate after a CasaOS release with `go run ./scripts/casaos-store -zip … -out internal/addons/store/casaos.json`.
- **Conversion at start-up** (`internal/addons/casaos.go`, `Store.Load` → `Prepare`): every app is turned into a
  Yubeos package. `/DATA/AppData/$AppID/…` becomes `<addons>/<id>/appdata/…` and every other `/DATA/…` becomes
  `<addons>/<id>/data/…`, so an add-on never writes outside the tree the helper accepts; compose `environment`
  values that name those paths are rewritten the same way. Ports (long and short syntax), mounts and the
  permissions the compose file actually asks for are derived from the file itself.
- **Permissions.** `privileged`, `network_mode: host`, a `docker.sock` mount, `devices:` entries and `/dev/...` bind
  mounts are declared in the generated manifest, so the admin approval dialog (`422` → confirm → retry) names exactly
  what the app gets. Host `pid`/`ipc` namespaces, `/run`, `/` and other system binds are still refused: those apps
  appear in the store with the reason instead of disappearing (9 of 183 today, e.g. Glances, Netdata, Roon Server).
  Two narrow allowances make ordinary apps work: a **read-only** mount of `/etc/localtime`, `/etc/timezone`,
  `/etc/resolv.conf` or `/etc/hosts` (the conversion forces `:ro`), and a bind mount of a device file the manifest
  declares (`/dev/dri`, `/dev/net/tun`, `/dev/kvm`, …).
- **Install.** `POST /addons/{id}/action` with `action: install` looks in the Yubeos catalogues first and then in the
  store; the converted compose file, the generated `compose.yubeos.yaml` (labels plus `no-new-privileges`) and
  `addon.yaml` are written to the add-on directory and `compose.lifecycle` starts them like any other add-on.
- **Container logs.** `GET /addons/{id}/logs?lines=1..500` (administrator) reads the last lines through the new
  read-only helper method `compose.logs`, which resolves the add-on directory exactly like `compose.lifecycle`
  (symlink-safe, inside `/var/lib/yubeos/addons`) and runs a fixed `docker compose … logs --no-color --tail N`.
  Output is capped at 256 KiB and the newest lines win. `404` means the helper resolved the id and found no
  package (it surfaces as the typed `addons.ErrNotFound`, never as a message match), `502` means the package exists
  but Docker or the helper failed, `503` means no log source is wired at all.
- **API/UI.** `GET /addons/store` returns the converted apps with their installed state, ports, mounts, permissions
  and the refusal reasons; `/addons` gained a searchable, category-filtered card grid, a detail dialog (description,
  ports, mounts, permissions, screenshots, website) and a log viewer for installed add-ons. Icons and categories are
  also written as container labels (`dev.yubeos.icon`, `dev.yubeos.description`, `dev.yubeos.categories`) so the
  installed list shows them.
- **Icons without the CDN.** The catalogue names its icons on `cdn.jsdelivr.net`. `GET /addons/store/icon/{id}` fetches
  one on first use, stores it under the state directory (`store-icons/<id>.<ext>`, ≤ 512 KiB) and serves it from
  Yubeos afterwards, so the grid renders on a NAS without internet access and opening `/addons` no longer contacts a
  public CDN for every card. SVG is served with `Content-Security-Policy: sandbox` and `X-Content-Type-Options:
  nosniff`: a remote icon opened directly can never run script on Yubeos' origin. Screenshots in the detail dialog
  still point at the CDN.
- **Updates.** A store card (and the installed row) shows `updateAvailable` when the version the store publishes is
  different from the installed one, with an **Update** button that runs the existing `compose.lifecycle` update. The
  comparison is an inequality on the normalised version string, not semver: CasaOS versions are free-form.
- **Custom compose apps (2026-12-08).** `POST /addons/import` (administrator, step-up) takes `{id?, name?, compose,
  acceptPermissions}` and runs the pasted document through exactly the same path: `addons.CustomApp` validates the
  YAML and the services, `ValidateApp` builds the manifest, converts the compose file and applies `CheckCompose`, then
  `InstallStore` writes the package. Host `pid`/`ipc` namespaces, system binds and undeclared devices are refused with
  the reason (`422`), an id that is already installed is a `409`, and the body is bounded to 300 KiB. The page has an
  "Install from compose" dialog with the id, the name, the document and an explicit permission checkbox.
- **A package that does not start stays visible (2026-12-08).** The install writes the package and only then asks
  the helper to start it, so a failed start used to leave files on disk that nothing listed: the add-on vanished and
  the dialog closed as if it had worked. The start failure is now a typed `addons.StartError` and the import answers
  `502` with a message that says the add-on was installed and why it did not start, so the dialog keeps that reason
  in front of the admin and refreshes the list behind it. `GET /addons` merges the packages found under the add-ons
  directory (an `addon.yaml` in each id directory) with the containers the helper sees, so such an add-on is listed
  with state `failed` and its **Start**, **Log** and **Remove** buttons; it has no URL until it runs, and re-importing
  the same id is a conflict because the package is already there. The store also treats it as installed, so the card
  offers **Update** rather than a second install.
- **Not done.** No store refresh over HTTP (the embedded copy is what ships), no signature on the store, no
  image-digest pinning, and the conversion has never run against a live Docker daemon (TD-038): the generated
  packages are validated by tests (`TestBuiltinStore` converts all 183 apps and runs `CheckCompose` on each).
