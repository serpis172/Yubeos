# Module: File Explorer

Route `/files` · Roles: user, admin · Backend: `internal/files` (no `fsworker` process) · API: [`/files/*`](../API.md#files)

From the sketch: breadcrumb bar `/ … / … /`, a table with **Name · Date · Type**, expandable rows (`>`), and **Upload** / **Download** buttons at the bottom.

## 1. UX specification

- **Breadcrumb** (clickable segments, editable on click for typing a path, copy-path button).
- **Table** (TanStack Table, virtualised for ≥ 10 k entries): Name (icon + name + chevron for folders), Date (modified; absolute on hover), Type (folder, MIME-derived label, extension), Size (extra column vs. sketch; useful and cheap), Owner/Permissions (hidden by default, toggle).
- **Expandable rows:** clicking `>` lazy-loads children inline (tree-in-table); state kept in URL query for deep links.
- **Selection:** click, shift-click, ctrl-click, keyboard (↑↓, space, Enter, Backspace for parent).
- **Upload:** button + drag-and-drop anywhere on the table; queue panel with per-file progress, cancel, retry; folders supported (via `webkitdirectory`).
- **Download:** single file → direct stream; folder or multi-selection → **streamed ZIP** (no temp file).
- **Context menu / toolbar (v1):** New folder, Rename, Delete (confirmation, typed for > 100 items), Copy path. **v1.1:** Copy/Move/paste, properties, permissions editor. **v2:** text preview/editor, image preview.
- Empty/error states: permission denied (explains running-as-user semantics), path missing, root not configured.

## 2. Path model and policy

- Configured **roots** (`files.roots`, default `/mnt`) are the visible top level; the UI shows a root picker. Additional per-user roots: the user's `$HOME` if enabled.
- All paths are API-relative to a root: `{root: "/mnt", path: "tank/media/films"}`. The server canonicalises, rejects `..`, NUL, and anything escaping the root; symlinks are *not followed* by default (shown with a link badge).
- **As built** operations run as the daemon account (`yubeos`), so the kernel enforces `yubeos`'s permissions and `files.roots` is the real boundary (see §6). The per-user model below is the design, not implemented.

## 3. Execution model (designed): operations as the requesting user

**Not implemented.** The shipped code opens every path in-process with `os.Root` (per-root jail, no `..`/absolute/symlink escape) as `yubeos`; there is no helper method and no `cmd/yubeos-fsworker`. The design below explains why a per-user worker would be needed for real kernel isolation.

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

Unicode names, 255-byte limit, names beginning with `-`, spaces, sockets/FIFOs/devices (shown, not openable), sparse files, files changing during download, cross-filesystem rename (falls back to copy+delete job), ENOSPC mid-upload (partial file removed), quota exceeded on ZFS datasets, permission denied midway through a directory archive (entry skipped and listed in an `ERRORS.txt` entry).

## 5. Acceptance criteria (Phase 4)

1. A non-admin user cannot read or write anything their Linux account cannot (verified by integration tests with two accounts).
2. Upload of a 20 GB file works with ≤ 50 MB server RSS growth; killing the browser leaves no visible partial file.
3. Directory with 100 000 entries lists first page < 500 ms and scrolls smoothly.
4. ZIP of 5 000 files streams with constant memory.
5. Path-traversal, symlink-escape and TOCTOU test suite passes.

## 6. As-built notes (Phase 4)

- **Jail:** every request resolves `root` to one configured root and opens it with `os.Root` (`os.OpenRoot`, Go 1.24+), so `..`, absolute paths and symlinks pointing outside the root fail at the kernel-assisted layer instead of a string prefix check. The fsworker process from ADR-0015 was not required for the exposed operations: list/stat/open/rename/unlink all happen relative to the root descriptor. **The operations run as the daemon's account (`yubeos`), not as the requesting user**, so the kernel enforces that account's permissions; per-user isolation is not implemented (acceptance item 1 is open).
- **Listing:** `internal/files` returns a `FileList` with `entries` and a `next` cursor (name-based, `?after=`), NUL-safe names, `link` entries marked and never followed for downloads. The default order is case-insensitive name only (no directories first); `sort=size|date` puts folders first. The whole directory is read and every entry is `Info()`-ed before the page is sliced, so a 10 k-entry directory is bounded by the `limit` in the response but not streamed internally.
- **Upload:** raw body (`PUT /files/upload`) is streamed to a hidden `.yubeos-upload-*` file in the destination directory with `O_EXCL`, fsynced, then renamed; `overwrite=1` is required to replace an existing file. The request body is capped at 32 GiB (`maxUploadBytes` in the handler) and a failed/aborted copy removes the temporary file. There is no `Content-Length` free-space pre-check.
- **ZIP:** `POST /files/archive` streams a standard ZIP with the UTF-8 flag for non-ASCII names. Selected paths are capped at 5000 per request; symlinks, sockets, FIFOs and devices are skipped (never dereferenced, and not stored either); there is no total-size check before the first byte.
- **Handlers:** `/files/roots`, `/files/list`, `/files/stat`, `/files/download` (Range + `ETag` + `Content-Disposition: attachment`), `/files/upload`, `/files/mkdir`, `/files/rename`, `DELETE /files`, `/files/archive`. Every route requires the `user` role and, for mutating methods, the session CSRF token and Origin check. The `files` API-token scope exists but is not enforced separately: any authenticated user (or any non-admin token, including a `read` token) can call the mutating routes. Every path is re-validated server-side.
- **UI:** `/files` — root picker, breadcrumb, selection with a ZIP download, multi-file upload with a 409 → "replace?" confirmation, per-row rename/delete, direct download links (no blob buffering in JS).
- **Unit:** `yubeosd.service` keeps `ProtectSystem=strict` and gains `ReadWritePaths=` for exactly the configured roots through the generated drop-in `10-yubeos-roots.conf` (`yubeosctl dropin --print|--check|--reload`, run by `postinst`, checked by `doctor`). Roots under `/home`, `/root`, `/run/user`, `/proc`, `/sys` and `/dev` are reported instead of listed, because `ProtectHome=yes` hides them. A write refused with `EROFS` (drop-in missing or stale) becomes `409 read-only` with the command to fix it, not an internal error.
- **Tests:** jail escape (`..`, absolute, symlink out), paging, atomic upload with a concurrent writer, mkdir/rename/delete, ZIP contents and symlink handling.
- **Not done here:** p95 on 10 k entries and the two-user permission check need the VM lab (TD-007).
