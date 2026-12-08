# Module: Disk Manager (storage)

Route `/disks` · Roles: admin (read-only subset for user: none in v1) · Backend: `internal/storage`, `internal/shares` · API: [`/storage/*`, `/shares/*`](../API.md#storage)

From the sketch: left list **DISKS** (Disk 1 ›); detail header with an editable **name** (✎) and a hover card; table **Type · Capacity · Occupied · Pool · Tag** (e.g. `SSD · 546 GB · 312 GB · — · MAIN OS`); a **Disk health / utilisation and status** panel; and a lower area **Pool management, RAID & sharing (local)**.

## 1. Information architecture

```
Disk Manager
├── Disks            (inventory, alias, tags, health, utilisation)      — Phase 5a (read-only), 5b (alias/tags, SMART tests)
├── Pools            (ZFS pools, vdev topology/RAID level, scrub, status) — Phase 5c (read), 5d (write)
├── Datasets         (tree, quota, compression, snapshots)               — Phase 5e
└── Sharing          (SMB / NFS shares bound to datasets or paths)       — Phase 6
```

## 2. Disks

**Inventory** (`/sys/block` + `/proc/mounts` + `/dev/disk/by-id` + `smartctl -j -H -A`; `lsblk` is not called): id, model, serial, transport (SATA/SAS/NVMe/USB/virtio), **type** (`HDD` rotational=1, `SSD`, `NVMe`), capacity, partitions, mountpoints, pool membership, `isBoot` (backs `/` or `/boot`), `isRemovable`. Firmware and WWN are not exposed by the current inventory.

**Occupied:** for pool members: allocated share of the vdev; for plain volumes: `statfs` of mount; for unused disks: `0`. Never computed by summing files.

**Alias:** free-text name (1–40 chars) stored in `disk_meta` keyed by stable ID; shown everywhere (dashboard, pools). *Hover card* (sketch note "appears on hover: Disk 1"): alias, model, serial, id, size, temp, SMART verdict.

**Tags:** user tags (free text, colour) + **system tags** auto-derived and non-removable: `MAIN OS` (boot disk), `POOL:<name>`, `SPARE`, `UNUSED`, `FAILED`. A disk can carry many tags.

**Health:** SMART overall verdict (`PASSED/FAILED`), key attributes (reallocated, pending, uncorrectable, CRC errors, power-on hours, wear % for SSD, media errors for NVMe), temperature history, self-test log; actions: start short/long test (job), view results. Verdict logic: `FAILED` if SMART says so or any critical attribute > 0 growing; `WARN` on thresholds in config.

**Utilisation & status:** live read/write MB/s, IOPS, busy %, queue depth (from `/proc/diskstats`), status chip `ONLINE | DEGRADED | FAULTED | SPARE | UNASSIGNED`.

## 3. Pools and RAID (ZFS backend — [ADR-0006](../adr/0006-zfs-primary.md))

| User-facing layout | ZFS vdev | Min disks | Fault tolerance | Notes |
|---|---|---|---|---|
| Stripe (no redundancy) | plain vdevs | 1 | none | warn loudly |
| Mirror (RAID1) | `mirror` (2–3-way) | 2 | n−1 | best IOPS, simplest resilver |
| RAID-Z1 (RAID5-like) | `raidz1` | 3 | 1 disk | discourage with ≥ 8 TB disks (warning) |
| RAID-Z2 (RAID6-like) | `raidz2` | 4 | 2 disks | recommended default for ≥ 4 disks |
| RAID-Z3 | `raidz3` | 5 | 3 disks | |
| Stripe of mirrors (RAID10) | multiple `mirror` | 4 | 1 per mirror | |

**Create pool wizard:** pick disks (only `UNUSED`, never boot/in-use) → choose layout → name (regex `^[a-zA-Z][a-zA-Z0-9_.:-]{0,63}$`, reserved names rejected) → options: `ashift` (auto from sector size, default 12), compression `lz4` (default), `atime=off`, encryption (native, v1.1), optional log/cache/special/spare vdevs (advanced, v1.1) → **dry-run** (`zpool create -n`) preview of the resulting topology → step-up confirmation → job.

**Day-2:** status (health, scan state, errors per vdev), **scrub** start/stop + schedule (default monthly), replace disk, add vdev (with irreversibility warning), export/import (import lists candidates only; never auto-import), expand, clear errors. **Destroy pool** = destructive class + typed name + re-auth.

**Datasets:** create/rename/destroy, mountpoint, quota/reservation, compression, recordsize presets (general, media, db, vm), snapshots (manual + policies: hourly/daily/weekly retention), rollback (destructive), clone (v1.2), replication (post-1.0).

**Per-account visibility:** a tag `noPool<name>` on an account or on one of its groups hides that pool from the Disk Manager: the pools list omits it, its datasets answer `404`, and the administrator keeps every pool ([access §4.1](access.md)).

**Non-ZFS volumes:** single disk formatted ext4 (default) or XFS: wipe → partition (GPT) → `mkfs` → mount by UUID in a Yubeos-owned `/etc/fstab.d`-style fragment (`# managed by yubeos` block, `nofail`) → surfaced to Files/Sharing. Same safety rules (never touch boot/in-use disks). *Out of scope v1:* mdadm RAID, LVM, btrfs, Unraid-style parity pooling (Backend interface leaves the door open).

## 4. Backend interface

```go
type Backend interface {
    Capabilities(ctx) Caps                       // versions, features, JSON support
    Disks(ctx) ([]Disk, error)
    Pools(ctx) ([]Pool, error)
    PlanPool(ctx, PoolSpec) (Plan, error)        // dry run, returns topology + warnings
    CreatePool(ctx, PoolSpec, Approval) (JobID, error)
    Scrub(ctx, pool string, op ScrubOp) error
    Datasets(ctx, pool string) ([]Dataset, error)
    // … snapshots, replace, import/export
}
```

Implementations: `zfs` (real), `plain` (ext4/XFS), `mock` (deterministic fixtures incl. degraded pool, failing disk). Parsing strategy and fixtures are described in [ARCHITECTURE §14](../ARCHITECTURE.md#14-compatibility-and-version-probing); every parser has golden-file tests from real command output captured on OpenZFS 2.2 and 2.3.

## 5. Sharing ("local" sharing in the sketch)

- **SMB (Samba)** — primary. A share = `{name, path (dataset or directory under managed roots), comment, readOnly, guestOk, validUsers[], validGroups[], browseable, timeMachine, recycleBin, hostsAllow[]}`. Yubeos renders `/etc/samba/yubeos.conf`, validates it with `testparm -s`, then runs `smbcontrol all reload-config`. The `.deb` `postinst` adds `include = /etc/samba/yubeos.conf` to `smb.conf` (`/usr/libexec/yubeos/yubeos-samba-include add|check|remove`, idempotent, backup in `smb.conf.yubeos-orig`, removed again on `apt remove`; `yubeosctl doctor` warns when it is missing). Samba authenticates against its own password database, not `/etc/shadow`, so it needs a **Linux account** per person (Settings → Access creates the one a Yubeos account lacks — tick “Create the Linux account”, or run `sudo yubeosctl user add <account> --linux` — and maps an existing one) and each user sets an **SMB password** in the Sharing page (`GET/PUT /shares/smb-user`, own account only, never with an API token, step-up from remote addresses); the daemon passes it to the helper methods `samba.setpassword` (`smbpasswd -a -s`, password on stdin, only ordinary accounts with uid >= 1000) and `samba.userstatus` (`pdbedit -L -u`). Groups are written as `@group` inside the single `valid users` line (Samba has no `valid groups`).
- **NFS** — `/etc/exports.d/yubeos.exports`, `exportfs -ra`; v4 only by default; per-network ACLs.
- **ZFS properties** `sharesmb`/`sharenfs` are *not* used (Samba/NFS config stays explicit and portable).
- Share path must be inside a configured root; ownership/permissions preset helper (user/group, `0770`, ACL mode) — **applies to new datasets only, never recursively rewrites existing data without a confirm job**.
- Service control: enable/disable/restart `smbd`, `nmbd` (optional), `nfs-server`; live connection list (`smbstatus -j`).
- Drift detection: if the include file is modified externally, UI shows drift and offers *re-apply* or *adopt*.

## 6. Safety rules (enforced server-side)

1. Boot/OS disk and any disk with a mounted filesystem or active pool membership are **never** selectable for wipe/format/add.
2. Every create/destroy/format first runs a **plan** step; the UI shows the plan and the API requires the returned `planId` (expires 5 min, bound to current inventory hash) to execute — prevents acting on stale views.
3. Destructive actions: typed name + password step-up ([SECURITY §4.3](../SECURITY.md#43-step-up-confirmation-for-destructive-operations)).
4. No automatic pool import/export/destroy, ever.
5. All device references re-resolved from fresh inventory at execution time.

## 7. Acceptance criteria

- **5a:** with a real ZFS box and with the mock, Disks table shows correct type/capacity/occupied/pool/tag; hover card works; SMART panel matches `smartctl`.
- **5d:** create/scrub/replace/destroy exercised in VM tests with file-backed and virtual disks; a degraded mirror is displayed `DEGRADED` within one refresh; replace completes.
- **6:** a Windows client mounts an SMB share with the configured user and respects read-only; config survives `smbd` restart and reboot; external edit triggers drift.
- **5e:** create a dataset with a quota, snapshot it, change a file, roll back and see the old content; restore just one file from a snapshot while the rest of the dataset keeps its current content; a policy keeps exactly N snapshots per frequency across restarts; destroy needs the typed name and a step-up; an invalid snapshot name is refused before `zfs` runs (unit-tested on the mock; the real `zfs` path needs the VM lab, TD-038).

## 8. As-built notes (Phase 5)

- **Inventory (`internal/storage/disks.go`):** reads `/sys/block/*` (rotational, size, model, serial, transport; no WWN or firmware field), mounts from `/proc/mounts`; the stable id is the first `/dev/disk/by-id` entry that resolves to the device in directory order (usually `ata-*`, `nvme-*` or `wwn-*`, with no explicit preference), falling back to `/dev/<name>`; virtual devices (loop, ram, zram, dm-*, md*, sr*) are filtered, but a mount on a partition (`sda3`, `nvme0n1p2`, `mmcblk0p1`) or on a stacked device (LVM, LUKS, md, found through `/sys/block/*/holders`) is attributed to the physical disk, and an unmounted holder shows as `holder:<name>`: such a disk counts as in use and cannot be given to `zpool create`. SMART is read with `smartctl -j -H -A` when the tool works; a missing `smartctl` or an unsupported disk is silent (no capability flag is surfaced).
- **Pools (`zfs.go`):** `zpool list -H -p -o name,size,alloc,free,health,cap,frag` for capacity and `zpool status -p -L` per pool for topology/health/scan. There is **no JSON (`-j`) parser**: the text output is the only supported format. The parser tests use two inline fixtures (healthy pool with a mirror + stripe, degraded pool with a resilver and a faulted member); there are no golden files for scrubbing, errors, spares, cache/log or removed disks. Datasets come from `zfs list -H -p -r -t filesystem,volume -o name,type,used,avail,refer,quota,mountpoint,compression`.
- **Metadata:** `disk_meta` (alias, user tags) and the derived system tags (`MAIN OS`, `UNUSED`, `FAILED`, `POOL:<name>`) are merged server-side, de-duplicated case-insensitively and sorted; a user tag with the same spelling as a system tag is merged, not removed.
- **Plan → confirm:** `POST /storage/pools/plan` validates the layout (vdev shape, disk count per RAID level, disks that are boot/mounted/pool members/removable, 8 TB RAID-Z1 warning) and stores the plan for 5 minutes, bound to the inventory hash. `POST /storage/pools` needs the `planId`, the pool name typed back and step-up; a wrong name leaves the plan usable, a successful create deletes it. Destroy requires the pool name typed back plus step-up (no plan).
- **Backends:** `ZFS` (exec) and `Mock` (deterministic demo data) implement the same interface; `--demo` seeds disks, a healthy pool and datasets so the UI can be built without hardware. **`zpool create/scrub/destroy/export` run through `yubeos-priv`** (`storage.pool.create`, `storage.pool.scrub`, `storage.pool.destroy`, `storage.pool.export` in `internal/privd/storage.go`): the packaged `yubeosd.service` runs as `yubeos` with only `CAP_NET_BIND_SERVICE` and cannot open `/dev/zfs`. `Service.Writes` (`storage.PrivilegedZFS`) sends the validated intent (pool, layout, disks, ashift, compression, atime) and the helper rebuilds the argv itself — closed sets for pool name, layout and compression, disks confined to `/dev` or `/dev/disk/by-id|by-path` with no `..` and no duplicates, so no caller-supplied flag reaches a root command. The plan keeps its `PoolSpec` server-side (`json:"-"`). Reads (`zpool list/status`) still run in the daemon. The `Capabilities.Provider` label `plain` exists but there is no plain-volume backend yet.
- **Datasets and snapshots (Item 6):** `internal/storage/datasets.go` validates a dataset name (`pool/child`, no `..`, 1–8 components), a quota (0 = none) and a compression from `lz4|zstd|gzip|off`, and exposes `Datasets`, `CreateDataset`, `SetDataset`, `RenameDataset`, `DestroyDataset`, `Snapshots`, `CreateSnapshot`, `DestroySnapshot` and `RollbackSnapshot`. Writes go through `yubeos-priv` (`storage.dataset.*`, `storage.snapshot.*`): the helper rebuilds `zfs create -o quota=… -o compression=…`, `zfs set`, `zfs rename`, `zfs destroy [-r]`, `zfs snapshot` and `zfs rollback` from the validated intent, so no caller-supplied flag reaches the command; rollback deliberately omits `-r` (it refuses when newer snapshots exist instead of silently destroying them) and destroy/rollback need the full `dataset@snapshot` typed back plus step-up. Reads (`zfs list`, `zfs get`, `zfs list -t snapshot`) stay in the daemon.
- **Snapshot file browse and restore (Item 6):** `internal/storage/snapshot_files.go` adds `DiffSnapshot` (`zfs diff -H dataset@snapshot`, at most 500 changes: `added`, `modified`, `removed`, `renamed` with its current path) and `RestoreSnapshotFile` (one file copied back over the live one). Both go through `yubeos-priv` (`storage.snapshot.diff|restore`): the helper resolves the mountpoint with `zfs get -H -o value mountpoint`, refuses `none`/`legacy`/`-`/`/` and relative mountpoints, normalises the path (relative, no `..`, no empty component, never `.zfs`), requires a regular file in the snapshot (a directory is what a rollback is for), and resolves **both** the snapshot path and the live one through directory descriptors opened with `O_NOFOLLOW` — `openat2` with `RESOLVE_NO_SYMLINKS` on Linux, a per-component walk only where the kernel (pre-5.6) or a seccomp filter does not offer it. A symlink in any component is therefore refused instead of followed — inside the snapshot, in a parent the restore has to create, or at the target — and swapping a directory for a symlink between a check and the open fails that open rather than redirecting root. The copy goes to a temporary `O_EXCL|O_NOFOLLOW` file in the destination directory and is moved into place with `renameat`, preserving mode, owner and mtime. The tests cover a link in an intermediate snapshot directory, a symlinked parent on the live side, and the check-then-open swap itself. Restoring is destructive (it overwrites the live file) and needs the full `dataset@snapshot` typed back plus step-up; it is audited as `storage.snapshot.restore` with the path. The mock keeps a copy of its in-memory file tree per snapshot so demo and tests exercise the same flow. Routes: `GET /storage/snapshots/diff`, `POST /storage/snapshots/restore-file`.
- **Automatic snapshots (`internal/storage/policy.go`):** `snapshot_policies` (migration `0014_snapshots.sql`) holds `hourly`/`daily`/`weekly` counts per dataset (0–168). `PlanPolicy` computes a new snapshot per elapsed bucket (`yubeos-auto-<hourly|daily|weekly>-<stamp>`) and which automatic snapshots to destroy so each frequency keeps exactly N; manual snapshots are never pruned and a policy never touches a name it did not create. `PolicyRunner` runs hourly inside `yubeosd`, logs one line per dataset and continues after a failed one. Rollback and destroy of a snapshot changed by a policy are still explicit, audited actions.
- **UI (Item 6):** each dataset on `/disks` opens a snapshots panel (take, roll back, delete — the destructive two need the full `dataset@snapshot` typed) and the retention editor, with "Apply now" starting a job the page follows; administrators create, re-quota, rename and destroy datasets from the same list, and "File…" on a snapshot lists the changed paths with a per-file restore button. Settings → System shows the job registry (state, progress, cancel).
- **Pool export:** `POST /storage/pools/{name}/export` (admin, step-up, pool name typed back) runs `zpool export <pool>` through the helper. It never deletes data: the datasets disappear from this host until the pool is imported again, and a busy pool makes `zpool` refuse. The demo backend removes the pool from its list. Pool **replace** and **import** are still not exposed (the `zpool replace`/`import` paths stay in the VM lab, TD-038).
- **Not verified here:** no ZFS in the build environment, so `zpool`/`smartctl` behaviour, scrub progress and destroy guards are covered by parsers/fixtures and unit tests only (TD-038).

## 9. As-built notes (Phase 6, sharing)

- **Model (`internal/shares`):** each share has a protocol (`smb`, `nfs`), name, absolute path, read-only flag, browseable/guest/time-machine/recycle options and `validUsers`/`validGroups`/`hostsAllow` lists. Validation rejects names that are not `[A-Za-z0-9._-]{1,32}` (and the Samba section names `global`, `homes`, `printers`), paths outside the configured roots or containing characters that could break a config line, and options the protocol does not support (NFS ignores SMB-only flags). **An NFS share must list at least one client** (`hostsAllow`: IP addresses or CIDR networks; `*` is refused) because NFS trusts the uid the client sends; the form has the field, and a share saved before this rule without clients is not exported (the rendered file says so in a comment) instead of being published to `*`. For SMB `hostsAllow` stays optional. IPv6 clients (`fe80::1`, `2001:db8::/32`) are written as they are; `exportfs` 2.6 accepts that form and the bracketed one, and rejects a prefix such as `/129`.
- **Rendering:** two whole files are generated deterministically from the sorted share list: `/etc/samba/yubeos.conf` and `/etc/exports.d/yubeos.exports`. There are no managed blocks and nothing is preserved from a previous file: the helper refuses content that does not start with `# Managed by Yubeos`, then replaces the file. Rendering is a pure function with golden-style unit tests, so a diff in the UI preview is the diff that would be written.
- **Apply:** Samba is written to a temporary file, validated with `testparm -s` (checked against Samba 4.19: there is no `-q` option, and an "Unknown parameter" warning, which testparm reports with exit status 0, is treated as an error), and only then renamed over `/etc/samba/yubeos.conf`; `smbcontrol all reload-config` runs afterwards (its failure is ignored). NFS is renamed into place first and then validated with `exportfs -ra`; if `exportfs` rejects it, the previous file is restored (or the new one removed when there was none) and `exportfs -ra` is run again. Before either step the helper checks the content against an allowlist of exactly what `shares.RenderSamba` / `RenderExports` emit (`internal/privd/shares_validate.go`): only share sections with the known parameters (no `include`, `root preexec`, `magic script`, `[global]`, line continuations) and only exports whose options are `ro|rw|sync|no_subtree_check|root_squash`, so a compromised daemon cannot turn a share file into code execution as root. `shares.status` returns only the current file digests (`smb`, `nfs`) — no service state. The packaged unit and AppArmor profile allow `/etc/exports.d` and `/var/lib/samba` (the SMB password database); the optional paths carry the `-` prefix in `ReadWritePaths=` because a missing path would otherwise stop the unit (`226/NAMESPACE`), and `tmpfiles.d/yubeos.conf` creates `/var/lib/yubeos` before the helper starts.
- **Drift:** the API compares the digest of the rendered content with the file on disk and reports `in-sync`, `not-applied` or `drift` per protocol; the UI shows it as chips next to "Apply configuration". Local edits are never silently overwritten — applying is always an explicit action.
- **Storage:** definitions live in SQLite (`shares` table, migration `0006_shares.sql`); the files stay the source of truth for Samba/NFS.
- **Verified here against Samba 4.19 and nfs-utils 2.6:** `testparm` accepts what the renderer emits (and flagged two real mistakes: the non-existent `time machine` and `valid groups` parameters), `testparm` has no `-q`, an included file that does not exist is harmless, `smbpasswd -a -s` adds or changes an entry, `pdbedit -L -u` answers 255 "Username not found!" for a missing entry **and also when the database cannot be opened**, and `smbpasswd` fails without a writable `/var/lib/samba` but only warns when `/run/samba` cannot be created. **Not verified:** `smbd` serving a real Windows/macOS client, the kernel side of `exportfs` (the sandbox has no `nfsd`: the syntax, the per-client option groups, `\040` for spaces and IPv6 clients were checked with `exportfs -r -v`, the effective options were not), the systemd/AppArmor sandbox of `yubeos-priv` with a real service start, reboot persistence — VM-lab work (TD-038).
