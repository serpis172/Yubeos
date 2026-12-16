# Module: File Explorer

Route `/files` · Roles: user, admin · Backend: `internal/files`, with every write and read handed to `cmd/yubeos-fsworker` running as the caller's Linux account (`--demo` and a Yubeos-only account stay in-process) · API: [`/files/*`](../API.md#files)

From the sketch: breadcrumb bar `/ … / … /`, a table with **Name · Date · Type**, expandable rows (`>`), and **Upload** / **Download** buttons at the bottom.

## 1. UX specification

- **Breadcrumb** (clickable segments, editable on click for typing a path, copy-path button).
- **Table** (TanStack Table, virtualised for ≥ 10 k entries): Name (icon + name + chevron for folders), Date (modified; absolute on hover), Type (folder, MIME-derived label, extension), Size (extra column vs. sketch; useful and cheap), Owner/Permissions (hidden by default, toggle). *Design target; as built: Name, Size and Modified columns, server paging, folders open instead of expanding inline, no TanStack Table, no sortable headers and no virtualisation.*
- **Expandable rows:** clicking `>` lazy-loads children inline (tree-in-table); state kept in URL query for deep links.
- **Selection:** click, shift-click, ctrl-click, keyboard (↑↓, space, Enter, Backspace for parent).
- **Upload:** button + drag-and-drop anywhere on the table; queue panel with per-file progress, cancel, retry; folders supported (via `webkitdirectory`).
- **Download:** single file → direct stream; folder or multi-selection → **streamed ZIP** (no temp file).
- **Context menu / toolbar (v1):** New folder, Rename, Delete (confirmation, typed for > 100 items), Copy path. **v1.1:** Copy/Move/paste, properties, permissions editor. **v2:** text preview/editor, image preview.
- Empty/error states: permission denied (explains running-as-user semantics), path missing, root not configured.

## 2. Path model and policy

- Configured **roots** (`files.roots`, default `/mnt`) are the visible top level; the UI shows a root picker. Additional per-user roots: the user's `$HOME` if enabled.
- All paths are API-relative to a root: `{root: "/mnt", path: "tank/media/films"}`. The server canonicalises, rejects `..`, NUL, and anything escaping the root; symlinks are *not followed* by default (shown with a link badge).
- **A root is an object or a plain string.** `path` is required; `label` is the picker name (default: the base name); `groups` lists Linux groups — the caller's mapped Linux account (the one the terminal and SMB run as) must be a member of at least one of them, and a root without groups is visible to every account that has a Linux identity, which is exactly what the string form has always meant; `mode: ro` refuses every write while reads keep working.

  ```yaml
  files:
    roots:
      - /mnt/media                 # string: every signed-in user, writable
      - path: /mnt/backup
        label: Backup
        groups: [backup]           # members of the Linux group backup only
        mode: ro
      - path: /srv/family
        groups: [family, media]    # any of the groups is enough
  ```

- **Visibility is resolved per request.** The Yubeos access rules come first ([access](access.md)): a root with rules is decided only by them, folder by folder. A root without rules follows the **groups of the mapped Linux account** (`users_meta.linux_user`, the account behind the terminal and SMB; `os/user`: `/etc/passwd` + `/etc/group`, cached for 30 s). The Yubeos account name is never looked up in `/etc/group`: an account that exists only in Yubeos has no Linux identity, so it sees **only the roots a Yubeos rule grants** — not even the roots `files.roots` declares without groups. The administrator role sees every configured root (`files.Access.Admin`): the owner of the machine cannot be locked out of its own data by a group that does not exist, and `mode: ro` still refuses its writes. A non-admin with a Linux identity sees a root when that account is in one of the groups. An unknown Linux account, or a failed lookup, sees only the roots without groups — the filter fails closed. A root the caller cannot see answers exactly like a missing one (`404`), so the API is not an existence oracle.
- **As built** the filter above is the daemon's decision, and the work itself runs in a worker that carries the caller's Linux account, so the kernel applies that account's permissions inside the root as well (§3). The filter stays: it is what answers `404` before any disk access, and what hides a folder from the listing.

![The File Explorer: roots, folders, the Share action and the activity tray](../images/files-explorer.png)

*A demo root: the toolbar, the folder rows with their per-row actions, and the activity tray in the top bar.*

## 3. Execution model

**Stage 1 — application filter (implemented 2026-12-04, [ROADMAP Item 7](../ROADMAP.md)).** The visibility rules of §2: `files.roots` objects with Linux groups, the root list computed per principal and filtered before any disk access, `mode: ro` enforced server-side, and the `files` API-token scope enforced on the `/files/*` routes. This closes the "every signed-in user sees every root" exposure for every root that has groups, without a new process model. It is a filter in one process, so it cannot enforce what the operating system owns: two roots with the same groups, or a `yubeos` account that can chmod its way around the filter, remain a stage-2 problem.

**Stage 2 — kernel isolation (worker delivered 2026-12-08).** `cmd/yubeos-fsworker` is started by `yubeos-priv` (`fsworker.spawn`, credentials via `syscall.Credential`, socketpair handed to the daemon over `SCM_RIGHTS`), speaks a framed protocol with list/stat/open/mkdir/rename/remove and descriptors for bulk data, contains every path with `os.Root`, exits after five idle minutes, and is unit-tested for the protocol and every escape.

**Stage 3 — switch (2026-12-09, ZIP download added 2026-12-10).** `internal/files` now hands the work to that worker: list, stat, download, upload, mkdir, rename, delete, view, save, ZIP extraction and **ZIP download**. The daemon keeps the policy half (visible roots, the caller's level on the path, a `mode: ro` root) and refuses before any call; a spawn failure is an error, never a silent fall back to `yubeos`. A session is reused for a minute, shorter than the worker's five-minute idle exit, so a cached session is never one the worker has already given up on. Uploads and saves keep the write-then-rename shape (a hidden temporary file, an `fsync`, a rename) and each call carries the request's context, so a closed tab or a server deadline cancels the call instead of waiting for the 30 s bound. `Archive` asks the worker for `stat` and paginated `list` to walk the selection and `open` for the bytes of every regular file, which it streams into the `zip.Writer`: the daemon writes the archive but does not read a user file (TD-042).

```mermaid
sequenceDiagram
    autonumber
    participant B as Browser (/files)
    participant D as yubeosd
    participant P as yubeos-priv
    participant W as yubeos-fsworker (uid alice)
    participant K as Kernel
    B->>D: PUT /files/upload?root=r1&path=docs&name=a.txt
    D->>D: policy: root visible · level write · not mode ro
    D->>P: fsworker.spawn(user=alice)
    P->>W: fork with alice's uid, gid and groups, over a socketpair
    P-->>D: socket endpoint (SCM_RIGHTS) — cached for 60 s
    D->>W: open ".yubeos-upload-x" (O_CREATE|O_EXCL)
    W->>K: openat2 inside the root, as alice
    K-->>W: EACCES when alice may not write there
    W-->>D: descriptor (SCM_RIGHTS)
    D->>W: rename ".yubeos-upload-x" → a.txt
    D-->>B: 201 Created
```

**Decision (2026-12-04): hybrid, option C.** Stage 1 is an application-level visibility filter (`files.roots` as `{path, label, groups, mode}`, per-principal root list, API refuses a hidden root before touching the disk), shipped first because it closes the most obvious exposure without waiting for a new process model. Stage 2 is the worker below, which is the end state: only the kernel can make File Explorer agree with SMB/NFS, and a filter alone cannot pass acceptance criterion 1. Writes move from `yubeosd` to the worker, so the generated `ReadWritePaths=` drop-in moves to `yubeos-priv.service` in the same change; do not move it earlier. Full design, sub-decisions (visibility, admin, config migration, API tokens) and acceptance: [ROADMAP Item 7](../ROADMAP.md).

Go cannot safely `setuid` per request (credentials are process-wide). Design:

```
yubeosd ──fsworker.spawn(uid,gid,groups)──▶ yubeos-priv ──fork/exec with Credential──▶ yubeos-fsworker (as user)
yubeosd ⇄ fsworker over a socketpair (FD passed by SCM_RIGHTS): list / stat / open(read|write) / mkdir / rename / remove
```

- One worker **per active user session**, started lazily, idle-killed after 5 min, max 1 per session.
- The worker is a tiny static binary (`cmd/yubeos-fsworker`) with a minimal command set and `RLIMIT`s; it uses `openat2(RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS)` relative to a root dirfd.
- Bulk data (upload/download) does **not** pass through the RPC framing: the worker hands back an open file descriptor and `yubeosd` streams it (`io.Copy` / `sendfile`). Uploads write to a temporary hidden file in the destination directory, `fsync`, then `rename` (atomic; no partial files visible).
- Revisit trigger: p95 listing latency > 300 ms ([ARCHITECTURE §15](../ARCHITECTURE.md#15-trade-offs-and-what-we-will-revisit)).

## 4. Transfer details

| Aspect | Decision |
|---|---|
| Download | `GET /files/download` honours `Range` and `If-Range`, `ETag` = size+mtime, `Content-Disposition: attachment; filename*=UTF-8''…`, always `attachment`, `nosniff` |
| Archive | `POST /files/archive` → streamed ZIP (`archive/zip`, always Deflate for files, Store for directory entries); no symlink traversal, symlinks are skipped |
| Upload | `PUT /files/upload?root=&path=&name=` raw body streaming (no multipart buffering); `Upload-Offset` based **resumable** chunks in v1.1; 32 GiB per request today, no free-space pre-check |
| Conflicts | `409` with `existing` metadata; UI offers replace / keep both / skip |
| Names | NFC-normalised on display only; byte-exact on disk; reject `/` and NUL; warn on trailing dots/spaces and case collisions (SMB clients) |
| Large dirs | Server-side pagination (`limit`, `cursor`), default 500; sort server-side by name/date/size/type |
| Type detection | extension map + `http.DetectContentType` on first 512 B only when needed (lazy) |

## 4.1 Edge cases to test explicitly

The editor adds a few of its own: a file changed by another tab between read and save, a file larger than 4 MiB, a binary file opened by name (a `.txt` that is not UTF-8), a symlink named like a note, and a read-only root.

Unicode names, 255-byte limit, names beginning with `-`, spaces, sockets/FIFOs/devices (shown, not openable), sparse files, files changing during download, cross-filesystem rename (falls back to copy+delete job), ENOSPC mid-upload (partial file removed), quota exceeded on ZFS datasets, permission denied midway through a directory archive (entry skipped and listed in an `ERRORS.txt` entry).

## 5. Acceptance criteria (Phase 4)

1. A non-admin user cannot read or write anything their Linux account cannot (verified by integration tests with two accounts). **Code met, lab partially run (2026-12-10):** every operation, ZIP download included, runs in a worker that carries the caller's Linux account, so the kernel makes the decision; the filter above still answers `404` for a root the caller cannot see. The run below used one Linux account (this sandbox cannot become a second one) and no Samba/NFS mount, so the two-account half and the SMB/NFS agreement are still to do in the VM lab (RELEASE §3 P4).
2. Upload of a 20 GB file works with ≤ 50 MB server RSS growth; killing the browser leaves no visible partial file.
3. Directory with 100 000 entries lists first page < 500 ms and scrolls smoothly.
4. ZIP of 5 000 files streams with constant memory. **Met by construction (2026-12-10):** the writer streams member by member through worker descriptors, with no buffer of the archive in memory; the 5 000-file run itself is still to do.
5. Path-traversal, symlink-escape and TOCTOU test suite passes.
6. Editing says what happened: the save is atomic, a concurrent change is refused rather than overwritten, and a file that cannot be edited (binary, truncated, read-only root) never offers a save button.

## 5.1 Run 2026-12-10 (userland lab, real binaries)

`yubeosd` + `yubeos-priv` + `yubeos-fsworker` from this tree, SQLite, HTTPS on `127.0.0.1:18443`, fresh state. `files.roots`: `r1` `/tmp/lab/data/rw` (`groups: [yubeos-lab]`, `mode: rw`), `r2` `/tmp/lab/data/ro` (`mode: ro`), `r3` `/tmp/lab/data/hidden` (`groups: [yubeos-lab]`), `r4` with `mode: ro` and a path that does not exist.

| Check | Result |
|---|---|
| Admin session on `r1`: list, mkdir, upload, rename, download, view, save | `200`/`201`, `docs/note.txt` saved and read back as `saved by alice` |
| ZIP of `docs/` through the API | `200`, members `docs/`, `docs/b.txt` (`hello alice`), `docs/sub/`, `docs/x/` |
| Worker actually used | one `fsworker.spawn` in the helper log for every request; one `yubeos-fsworker` process for the account |
| Session reuse | every request above used that one worker: the helper log holds a single `fsworker.spawn`; the unit test `TestPrivWorkersReuseASessionForAMinute` pins the 60 s window and the per-account separation |
| Idle exit (5 min) | the worker was left alone at 13:07:50 and was gone at 13:12:50, exactly 300 s later; the next request answered `200` and the helper log shows a second `fsworker.spawn`, so the daemon starts a new worker after the old one exits |
| Hidden root `r3` (non-admin, no Linux identity) vs unknown `r99` | both `404`, problem documents identical apart from `requestId` |
| A non-admin with no Linux identity sees | `{"roots":[]}` — the filter fails closed, as §2 says |
| `r2` (`mode: ro`) write attempts (upload, mkdir, rename, delete, save, extract) | `403 root-read-only` for each; `readme.txt` unchanged on disk |
| `r4` (`mode: ro`, path absent) upload and mkdir | `403 root-read-only`, so the policy ran before the disk; `list` on the same root is `404` because a read does reach it |
| p95 of `GET /files/list` on 10 000 files, 20 requests, `curl -w '%{time_total}'` | `0.062 s` p95 (median `0.049 s`, max `0.062 s`) at the default 500 entries; `0.071 s` p95 with `limit=2000`. Target S-2 is `< 300 ms` |

Not run, and why: two real Linux accounts in one root and the SMB/NFS agreement (this sandbox has no second Linux account to become, no root for `useradd`, and cannot mount Samba or NFS); the 20 GB upload and the 100 000-entry page.

## 6. As-built notes (Phase 4)

- **Jail:** every request resolves `root` to one configured root, and the worker opens it with `os.Root` (`os.OpenRoot`, Go 1.24+), so `..`, absolute paths and symlinks pointing outside the root fail at the kernel-assisted layer instead of a string prefix check. **The operations run as the caller's Linux account** (stage 3), so the kernel enforces that account's permissions inside the root, the ZIP download included; the daemon's own `os.Root` remains only for `--demo` and for a Yubeos-only account with no Linux identity.
- **Per-principal visibility (Item 7 stage 1):** `internal/files` holds one `rootEntry` per configured root with its groups; `Roots(Access)`, `root(Access, id)` and `open(Access, …)` filter them, so every public method takes the caller and a hidden root returns `ErrRootNotFound` before `os.OpenRoot` runs. Groups come from `files.LinuxGroups` (`os/user`, no cgo/NSS plugins, 30 s cache) unless a lookup is injected. Root IDs are assigned before filtering (`r1`, `r2`, … in configuration order), so an ID does not move when a caller's groups change. Group names are not exposed by the API.
- **Read-only roots:** `mode: ro` is checked in `Upload`, `Mkdir`, `Rename` and `Delete` and answered as `403 root-read-only`; listing, download and ZIP keep working. The UI hides the write actions for such a root, but the server refuses them regardless.
- **API tokens:** the `files` scope is enforced per route on top of the role check: a token may read with any scope, while `PUT`/`POST`/`DELETE` need `files` on `/files/*` (or `admin`). A `read` token can no longer upload or delete; this also closes the TD-021 gap for these routes.
- **doctor:** `yubeosctl doctor` reports every root without groups as `files.isolation` with a warning, because such a root is reachable by every account with a mapped Linux identity (an account that lives only in Yubeos reaches it only through an access rule) — the string form included, so existing installations are never locked out silently. It also reports every group named in `files.roots` that `/etc/group` does not have (`files.groups`), because a typo there hides the root from every non-admin account and looks like data loss; configuration validation cannot catch it, since the machine's groups are not known when the file is parsed.
- **Viewer and editor (2026-12-08):** `GET /files/content?root=&path=` answers `FileContent` (path, name, size, MIME, ETag, `binary`, `truncated`, `writable`, `modifiedAt`, and the text). The read is bounded to 4 MiB: a larger file is `truncated` and the UI disables saving; a NUL byte or invalid UTF-8 marks it `binary` and no content is sent. Symlinks, devices and folders are refused (`422`), and a root in `mode: ro` still reports the content read-only. `PUT /files/content` saves through a temporary file, an `fsync` and a rename over the target with the file's own mode, so a crash never leaves half a note, and it keeps the ETag contract: the `etag` the editor opened with is compared before the write and a mismatch answers `409 stale` instead of silently losing the other edit (an empty `etag` overwrites on purpose). The editor only replaces existing files — creating one goes through upload. `/files` gained a viewer dialog with a Markdown preview (rendered by a dependency-free renderer that escapes everything first), CSV/TSV tables, pretty source editing with line numbers, JSON/text editing with `Ctrl`/`Cmd`+`S`, and blob previews for images, PDF, audio and video (the download route is `application/octet-stream`, so a blob URL is what keeps a document type off the page's origin).
- **Listing:** `internal/files` returns a `FileList` with `entries` and a `next` cursor (name-based, `?after=`), NUL-safe names, `link` entries marked and never followed for downloads. The default order is case-insensitive name only (no directories first); `sort=size|date` puts folders first. The whole directory is read and every entry is `Info()`-ed before the page is sliced, so a 10 k-entry directory is bounded by the `limit` in the response but not streamed internally.
- **Upload:** raw body (`PUT /files/upload`) is streamed to a hidden `.yubeos-upload-*` file in the destination directory with `O_EXCL`, fsynced, then renamed; `overwrite=1` is required to replace an existing file. The request body is capped at 32 GiB (`maxUploadBytes` in the handler) and a failed/aborted copy removes the temporary file. There is no `Content-Length` free-space pre-check.
- **ZIP:** `POST /files/archive` streams a standard ZIP with the UTF-8 flag for non-ASCII names. Selected paths are capped at 5000 per request; symlinks, sockets, FIFOs and devices are skipped (never dereferenced, and not stored either); there is no total-size check before the first byte. **Through the worker (TD-042, 2026-12-10):** the daemon asks `stat` for each member, `list` (pages of 2000) for each folder and `open` for each regular file, and streams the descriptor into the `zip.Writer`; a member that vanished between the `stat` and the `open` is skipped, and one the account cannot open fails the archive instead of producing a partial ZIP. The member mode is kept from the worker's `lstat` answer. Tests: `TestWorkerArchivesAZip`, `TestWorkerArchiveSkipsASelectedSymlink`, `TestWorkerArchiveFailsOnAnUnreadableFile`, `TestWorkerArchiveSkipsAMemberThatVanished`, `TestArchiveReadsThroughTheWorkerOnly`.
- **Handlers:** `/files/roots`, `/files/list`, `/files/stat`, `/files/download` (Range + `ETag` + `Content-Disposition: attachment`), `/files/upload`, `/files/mkdir`, `/files/rename`, `DELETE /files`, `/files/archive`. Every route requires the `user` role and, for mutating methods, the session CSRF token and Origin check. Mutating methods additionally need the `files` token scope when the caller is an API token. Every path is re-validated server-side.
- **UI:** `/files` — root picker, filter, breadcrumb, checkbox selection with a ZIP download, multi-file upload with a 409 → "replace?" confirmation, file viewer/editor (`GET/PUT /files/content`), extraction of a `.zip` from the folder menu, direct download links (no blob buffering in JS), and a labelled **Actions ▾** menu per row (Open, Download, Extract ZIP, Share this folder for administrators, Rename, Delete). Since 2026-12-16 the menu is the shared `Menu` component (portal `role="menu"`, 34 px `menuitem`s, arrow/Home/End/PageDown/PageUp/Escape/Tab keys, focus to the first item and back to the trigger, dismissal on outside pointer, wheel, touch scroll, resize or focus leaving); the old 12 px glyph buttons and `.iconButton` were removed. Not built: drag-and-drop, expandable folder rows, sortable columns, virtualisation.
- **Unit:** both units keep `ProtectSystem=strict`. Since the writes happen in the worker, the generated drop-in `/etc/systemd/system/yubeos-priv.service.d/10-yubeos-roots.conf` (`yubeosctl dropin --print|--check|--reload`, written by `postinst`, removed by `postrm`, checked by `doctor`) lists exactly the configured roots for **`yubeos-priv.service`**; `yubeosd.service` no longer has one, because it only reads inside a root. Roots under `/home`, `/root`, `/run/user`, `/proc`, `/sys` and `/dev` are reported instead of listed, because `ProtectHome=yes` hides them. A write refused with `EROFS` (drop-in missing or stale) becomes `409 read-only` with the command to fix it, not an internal error.
- **Share from the explorer (2026-12-09):** a folder row has a **Share this folder** action (administrators only) that creates the SMB or NFS share with the rules of Settings → Sharing (a bare share name, at least one client for NFS, read-only by default) and applies the configuration at once, so the export is live and not only stored. The share is named after the folder and the dialog shows the absolute path that will be exported, which is the path the worker and Samba see.

  ![The Share a folder dialog opened from a folder row](../images/files-share.png)
- **Context:** every public method of `internal/files` takes the request's `context.Context`. A worker call is bounded by `min(request deadline, 30 s)`, so a browser that closes a tab, or a request that the server gives up on, cancels the call; the cleanup of a half-written temporary file uses `context.WithoutCancel`, so it still runs when the caller is gone.
- **Symlinks, aligned (2026-12-09):** the local path refused a symlink, a device and a FIFO as text (only a regular file is opened), while the worker path followed a link that stayed inside the root and would have shown or saved through it. The worker now reports the `lstat` answer (`link`, `regular`) and both paths refuse with `422`/`invalid path`: one rule, two enforcement layers.
- **Extraction (2026-12-09):** `POST /files/extract` runs through the worker too — the daemon reads the archive (a read inside the root is allowed), the worker creates every folder and file, one `mkdir` per level and an `O_EXCL` (or `O_TRUNC` with `overwrite=1`) per member. Zip-slip is still refused in the daemon before any member name reaches the worker, and the 64 GiB budget still bounds a bomb.
- **Tests:** jail escape (`..`, absolute, symlink out), paging, atomic upload with a concurrent writer, mkdir/rename/delete, ZIP contents and symlink handling.
- **Worker (stage 3, wired):** `cmd/yubeos-fsworker` is built by `make build` and shipped by the `.deb` next to the helper, with a DAC-only AppArmor profile (`packaging/apparmor/usr.libexec.yubeos.yubeos-fsworker`) that `yubeos-priv` enters with `px`: the helper's own profile denies `/home` and lists only its state, which the worker must not inherit. It is registered by `yubeos-priv` as `fsworker.spawn`; `internal/fsworker` holds the protocol and the daemon-side client, `internal/files/worker.go` the transport and `privworker.go` the per-account factory. The helper refuses uid 0, another account without root and a missing/non-executable binary, builds the environment itself and passes the socketpair endpoint to the daemon over `SCM_RIGHTS`. The worker opens each request's root with `os.Root`, refuses `..`, absolute paths and NUL before the kernel does, masks open flags and never follows a symlink out of the root. Tests run the real worker over a socketpair (`internal/files/worker_test.go`): the wire format, the refusals, the descriptor path, a symlink, and a full ZIP extraction.
- **Lab run (2026-12-10):** §5.1 records the measured p95 (`0.062 s` on 10 000 files), the hidden-root `404`, the `403` of every write on a `mode: ro` root and the ZIP download through the worker. **Not done here:** the two-user *kernel* permission check (one real Linux account per user, files owned by them) and the two-account SMB/NFS agreement need the VM lab (TD-007, RELEASE §3 P4); this sandbox has no second Linux account and no Samba/NFS mount.
- **UI:** the root picker shows the roots the caller may see; a read-only root displays a "Read-only" badge and hides New folder, Upload, Rename and Delete. When no root is visible (every root is gated by a group the account is not in) the page says so instead of showing an empty picker.
