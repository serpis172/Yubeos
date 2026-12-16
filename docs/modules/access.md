# Access: users, groups and file permissions

Status: **implemented** (web/API enforcement) · Related: [files](files.md), [AUTHENTICATION](../AUTHENTICATION.md), [SECURITY](../SECURITY.md), [ROADMAP Item 7](../ROADMAP.md), API: [API §2](../API.md#access-administrator)

## 1. Why

Before this layer, who could see a file root was a property of the **Linux** groups in `files.roots`, and every account had to exist on the machine. That is fine for one person; it is the wrong tool when a household or a few friends share a NAS: an administrator cannot hand out "these folders, read-only" to one person without editing YAML, creating a Linux account and knowing which group names the machine has.

This module moves the decision into Yubeos: an administrator creates **groups** of Yubeos accounts and grants them a level on a root or on any folder inside it, from **Settings → Access**. The File Explorer and the API enforce it on every request. `files.roots` keeps working untouched and is still what decides a root that has no rules, so an installation that never opens the page behaves exactly as before.

## 2. Model

| Term | Meaning |
|---|---|
| **Level** | `view` (names only: listing shows the entry), `read` (download, preview, ZIP) or `write` (upload, mkdir, rename, delete). The levels are cumulative: `write` implies `read` implies `view`. |
| **Group** | A named set of Yubeos accounts (`access_groups`, `access_group_members`). Names are 2–32 characters: lowercase letters, digits, `-` or `_`, starting with a letter. |
| **Rule** | One subject (account or group) and one level on a root and a folder inside it (`access_rules`). `path` empty means the whole root. One rule per (root, folder, subject): saving again replaces the level. |
| **Managed root** | A root with at least one rule. Once a root is managed, **only** its rules decide: an account no rule names sees nothing, even if `files.roots` lists a Linux group it belongs to. Deleting the last rule hands the root back to `files.roots`. |

**Unmanaged roots and Yubeos-only accounts.** The fallback for a root with no rules is the groups of the **mapped Linux account** (`users_meta.linux_user`, the account the terminal and SMB run as), not of the Yubeos account name. An account that exists only in Yubeos has no Linux identity and therefore no such fallback: it sees no unmanaged root at all — not even one that `files.roots` declares without groups — and only a rule (for the account or one of its groups) can grant it a folder ([files §2](files.md#2-path-model-and-policy)).

**Inheritance.** A rule on a folder covers everything below it, at any depth; the effective level on a path is the **highest** level among the rules that cover it and name the caller directly or through one of their groups. There are no deny rules, so adding a more specific rule can only widen access — to take access away, remove the broader rule or lower its level.

**Visibility.** A folder appears in a listing when the caller has at least `view` on it *or* on something below it. A rule on `Media/Films` therefore makes the root and `Media` appear, showing only the path down to `Films`; the siblings are not listed at all, and asking for them directly answers `404` exactly like a missing folder (no existence oracle). The root carries the caller's level on the root itself, which is `none` in that case: the File Explorer shows the tree but no write actions there.

**Administrator.** The administrator role always has `write` on every configured root, whatever the rules say: the owner of the machine cannot be locked out of their own data by a typo. `mode: ro` still refuses writes, and being an administrator does not bypass the step-up for the routes that require it.

**Failure mode.** If the rules cannot be read (database error), the policy fails closed: the root is treated as managed with no access. An empty database — no rules at all — is not an error: it means "fall back to `files.roots`".

## 3. Enforcement

`internal/files` asks an `Authorizer` (`internal/access.Policy`, cached for 30 s and invalidated by every mutation) for two numbers on every request: the level on the path and the best level in the subtree. They drive:

| Operation | Needs |
|---|---|
| `GET /files/roots` | `view` somewhere under the root (the root's own level is reported separately) |
| `GET /files/list` | the folder must be visible; each entry is filtered by its own visibility |
| `GET /files/stat`, `/files/download`, `POST /files/archive` | `read` on the file; an unreadable path answers `404`, and archive entries the caller cannot read are left out |
| `PUT /files/upload`, `POST /files/mkdir/rename`, `DELETE /files` | `write` on the target, refused with `403 access-denied` (walking the tree with `view` only stays possible) |

Paths are validated as before (`os.Root`, no `..`, no symlink escape). A rule path is cleaned and refused if it contains `..`; the root is matched by its configured absolute path, not by the per-caller `rN` id, so reordering `files.roots` does not move permissions.

## 4. API

All routes require the administrator role and a recent step-up; every change is audited (`access.group.create|delete`, `access.group.member.add|remove`, `access.rule.set|delete`).

| Method | Path | Body / result |
|---|---|---|
| GET | `/access` | `{users, groups, roots, rules}` |
| POST | `/access/groups` | `{name, description}` → `201` group |
| DELETE | `/access/groups/{name}` | `204`; memberships and rules naming the group go with it |
| PUT · DELETE | `/access/groups/{name}/members/{user}` | `204` |
| PUT | `/access/rules` | `{root, path, subjectKind, subject, level}` → the stored rule |
| DELETE | `/access/rules/{id}` | `204` |
| PUT | `/access/modules` | `{subjectKind, subject, denied[]}`: the panels the subject may not use |
| PUT | `/access/tags` | `{subjectKind, subject, tags[]}`: replaces the subject's tags |

`users` is `users_meta`: accounts that signed in at least once, with the Yubeos groups they are in. `roots` is every configured root (the caller is an administrator).

## 4.1 Panels (modules) and tags

Folder rules decide **which files**; a second list decides **which panels** an account sees. The modules are `dashboard`, `files`, `disks`, `sharing`, `terminal`, `vms`, `addons`, `repopapers`, `security`, `access`; a non-administrator starts with all of them except `security` and `access` (which also need the administrator role). An administrator can **deny** modules per account or per group:

- the denial is checked in the API middleware on every route that belongs to a module (`moduleForPath`), so a hidden panel also answers `403 module-forbidden` when called directly;
- `GET /auth/me` returns `modules`, and the sidebar hides what is not in it;
- denials are additive: a module denied by any of the account's groups is off, and the **administrator role keeps every module** so an administrator cannot lock themselves out;
- a tag is a free-form label (up to 16 per subject, letters/digits/`:`/`-`/`_`). A few are shorthands: `noDashboard`, `noFiles`, `noDisks`, `noSharing`, `noTerminal`, `noVm`, `noAddons`, `noRepoPapers`, `noSecurity`, `noAccess`. Other tags (e.g. `noPool1`) are stored and shown but currently change nothing: pool-level visibility is a separate feature.

Example: the group `amici` denies `vms`, `security`, `access` and carries the tag `noTerminal`; every member sees Dashboard, File Explorer, Disk Manager, Sharing, Add-ons and Repo-Papers, and neither the terminal nor the virtual machines, in the UI and in the API.

## 5. As-built notes

- **Storage:** migration `0009_access.sql` (`access_groups`, `access_group_members`, `access_rules`), in the daemon database. Rules are keyed by root path and folder path, with a uniqueness constraint per subject.
- **Cache:** `access.Policy` keeps one snapshot (rules grouped by root plus username → groups) for 30 s. The daemon is the only writer and calls `Invalidate` after each change, so a new rule applies to the next request.
- **Admin page:** Settings → Access lists the accounts with their groups and roles, creates and deletes groups, adds and removes members, and shows every rule with root, folder, subject and level. The folder is a text field (a path picker is on the list below). The same page creates accounts (name, password, role, optional Linux account), changes a role, disables or deletes an account and resets a Yubeos password, and edits the denied panels and tags of an account or a group.
- **Linux accounts from the page:** `POST /users` and `PATCH /users/{username}` accept `createLinux`, which reaches **`yubeos-userd`** over `/run/yubeos-userd/users.sock`. That is a separate root service on purpose: `useradd` writes `/etc/passwd` and its lock/backup entries, which `yubeos-priv` — the process holding credentials and second factors — is not allowed to do ([SECURITY §4.4](../SECURITY.md#44-hardening-of-the-units)). Three methods with fixed argv — `users.create`, `users.setrole`, `users.remove` — name validated twice (the regexp here, `linuxacct.ValidName` there), reserved names refused (`root`, `nobody`, anything starting with `yubeos`), the Yubeos group chosen from the account's role (`auth.adminGroup`/`userGroup` from the same configuration file the daemon reads, never the request), the groups' uid range enforced by `useradd` itself. A refusal is `422 linux-account-refused` and stores nothing; an unreachable service is `502 linux-account-failed`. Homes live in `/var/lib/yubeos-userd/homes` because `ProtectHome=yes` hides `/home` inside both unit sandboxes. `internal/linuxacct` is the one implementation: the page and `yubeosctl user add --linux` create the same account, with the same argv, in the same home. If the account is created and the row cannot be saved, the page answers `500 linux-account-orphaned` naming the account, and submitting the form again reuses it — the service only adopts accounts it created itself, so somebody else's account is still refused. For the same reason a **role change on a mapped account** runs `usermod` (`users.setrole`) so the Linux group follows the row; if that fails the answer is `502 linux-group-failed` and the role is already stored. `SetRole` also refuses to run when the machine cannot resolve one of the account's supplementary group ids (a group removed while its members kept the gid): `usermod --groups` replaces the whole list, so running it would drop that membership, and the refusal names the id. `yubeosctl doctor` reports the same state as `linux.groups` for every Linux account Yubeos knows — the directories under `/var/lib/yubeos-userd/homes` (the base is `--linux-home`) plus every account the daemon database maps, which covers a mapping to an account created elsewhere — naming the unresolvable gids, so the administrator sees which account cannot change role before trying. The same two states travel with the account list: `GET /users` reports `unresolvedGroups` (those ids) and `linuxRoleMismatch` (`true` when the Linux account's Yubeos group disagrees with the stored role), and Settings → Access shows them as chips next to the row, with **Align Linux group** repeating the `PATCH` with the same role so the `usermod` step can be retried without a shell. `doctor` reports the mismatch as `linux.role`, and it now verifies the audit hash chain (`audit`) as SECURITY §8 already described. `GET /users` also returns `unmappedLinux`: the accounts Yubeos created that no row maps, which the page shows in its own card, with **map** (the ordinary `PATCH /users/{username}` with `linuxUser`) and **remove** (`DELETE /linux-accounts/{account}`, refused with `409` while a row still maps the account, and refused for accounts whose home Yubeos did not create).
- **Tests:** `internal/access/access_test.go` (inheritance, most-specific level, fallback for an unmanaged root, deleting a group, validation, write implies read), `internal/files/access_test.go` (filtered listings, `404` for unshared folders, `403` for a write without `write`, admin bypass), `internal/api/access_handlers_test.go` (the admin flow from group creation to the File Explorer, and the root returning to `files.roots` when the last rule goes), `internal/api/users_handlers_test.go` (`createLinux` on both account routes, the refusal and the unreachable service, and the per-account Linux warnings in `GET /users`), `cmd/yubeosctl/main_test.go` (the group each CLI path picks, and the checks doctor runs: the account it reports for an unresolvable supplementary gid, the mapping outside the managed base, the role/group mismatch and the audit chain), `internal/privd/users_test.go` (name validation, reserved names, the group the role picks, reuse of an account it created, `usermod`/`userdel` argv, `useradd` failures), `internal/linuxacct/linuxacct_test.go` (the shared argv, home mode and ownership, reuse of its own account, refusal of somebody else's, group move, removal limited to managed accounts, listing) and `internal/identity/linux_test.go` (the client's methods and error mapping). The save failure after the Linux account exists, the unmapped list and the role-group failure have their own cases in `internal/api/users_handlers_test.go`.

## 6. Not done

- **Accounts live in Yubeos; the OS still matters where it runs code.** An account can be created from this page with its own password, role and enable switch, and needs no Linux account to sign in, browse files through the model above, or use the other panels ([AUTHENTICATION §9.1](../AUTHENTICATION.md)). The terminal and SMB still run as a **Linux** account, so they require the optional `linuxUser` mapping. Yubeos can create that account itself: the form has a **“Create the Linux account”** box (and every account without one has a button in the list), which sends `createLinux: true` and has `yubeos-userd` run `useradd` — home directory under `/var/lib/yubeos-userd/homes`, `/bin/bash`, the `yubeos-admin`/`yubeos-user` group, locked password. `sudo yubeosctl user add <account> --linux` runs the same code from the console (same argv, same home, same groups), and promoting a mapped Yubeos account from either place runs the same `usermod` (`linuxacct.SetRole`). The person then sets an **SMB password** in the Sharing page. An account Yubeos created whose row does not exist is listed in the page's “Linux accounts without a Yubeos account” card, where it can be mapped or removed. Samba still authenticates that Linux account itself. The File Explorer now runs every operation as that mapped Linux account through `yubeos-fsworker` (stage 3, 2026-12-09), so the kernel enforces the folder rules for mapped accounts; a Yubeos-only account with no Linux identity stays in-process with the application rules only.
- **SMB and NFS do not follow these rules.** With one Linux account behind Yubeos, Samba cannot tell the users apart; shares keep their own `validUsers`/`validGroups` ([sharing](../modules/storage.md)), and the page says so. Kernel-level per-user enforcement is stage 2 of [ROADMAP Item 7](../ROADMAP.md).
- **No deny rules, no per-file rules, no quota.** Permissions are additive on folders; a single file inherits its folder.
- **Live refresh.** Another browser's change is visible within 30 s (the cache TTL) or immediately after its own reload; there is no push.
