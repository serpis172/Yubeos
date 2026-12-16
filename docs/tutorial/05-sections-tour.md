# 5. Sections tour

Each section has a module specification in [`docs/modules/`](../modules/). This page summarises what each page does today and points at the parts still missing.

| Section | Phase | Roles | Status |
|---|---|---|---|
| [Dashboard](#dashboard) | 2 | user, admin | ✅ |
| [Alerts](#alerts) | 5 | read: everyone · acknowledge/silence: admin | ✅ |
| [File Explorer](#file-explorer) | 4 | user, admin | ✅ (one Linux account per user) |
| [Disk Manager](#disk-manager) | 5–6 | admin (read: user) | ✅ pools, datasets, snapshots · 🟦 SMART test jobs, pool replace/import |
| [Terminal](#terminal) | 3 | admin (users if enabled) | ✅ (sandbox caveat, on-screen keys on phones) |
| [Add-ons](#add-ons) | 7 | browse: all · change: admin | ✅ list/lifecycle · 🟦 proxy, config form |
| [Repo-Papers](#repo-papers) | 8 | user, admin | ✅ |
| [Appearance](#appearance) | 1 | everyone (per account) | ✅ |
| [Security](#security) | 1 | user, admin | ✅ |

## Dashboard ✅

*Spec: [dashboard](../modules/dashboard.md)*

![Dashboard in demo mode](img/16-dashboard.png)

Live cards, refreshed about once per second over a WebSocket (the top-right pill says **Live**, **Reconnecting…** or **Updating every 2 s** when it fell back to polling):

- **CPU (one card per socket):** model, cores and threads, utilisation gauge, temperature, package power and frequency, a five-minute chart and a **heat grid with one cell per thread** (blue → amber → red as the load rises; hover for the exact value).
- **Memory:** a stacked bar of *Used*, *ZFS ARC*, *Cache and buffers* and *Free* (the ARC is shown separately because the operating system does not count it as cache), a usage chart and swap.
- **GPU (one card per NVIDIA card):** utilisation, temperature, power against its limit, fan, and VRAM bar.
- **Network (one card per interface):** download/upload rates, link speed and how much of it is used, errors. Virtual interfaces (`lo`, `docker0`, `veth…`) are hidden until you tick **Show virtual interfaces**.
- **Disks:** model, device name, type (HDD/SSD/NVMe), capacity, read/write rate, IOPS, busy bar and temperature.
- **System:** load averages and uptime.

If a source is unavailable the card says why instead of staying empty (for example “rapl: RAPL requires the privileged helper”), and a card whose data stops arriving is dimmed. Other sources keep working.

**Units:** in **Appearance** choose bytes per second (MB/s) or bits per second (Mbit/s) and °C or °F; the choice is saved to your account.

![Italian, bits per second, Fahrenheit, Midnight theme](img/18-dashboard-it-bits.png)

On a phone the cards stack into a single column:

![Dashboard on a narrow screen](img/17-dashboard-mobile.png)

**Where the data comes from (real hardware):** `/proc` and `/sys` for CPU, memory, network, disks and load; one long-lived `nvidia-smi` for NVIDIA GPUs; the privileged helper for CPU package power (RAPL counters are root-only). Disk temperatures need the kernel's `drivetemp` module for SATA drives ([TD-033](../engineering/TECH-DEBT.md)). History: the last hour is kept in memory and per-minute averages for 30 days in the database; the screen charts the last five minutes for now ([TD-034](../engineering/TECH-DEBT.md)).

## Alerts ✅

*Spec: [health](../modules/health.md)*

A background check runs every five minutes over the data the Disk Manager already has: pool state, pool and dataset
capacity, pool data errors, SMART verdicts, disk temperature, load, memory, a stale backup and a container that keeps
restarting. Each finding becomes one alert per `(rule, subject)`, and it appears in two places:

- the **Alerts** card on the dashboard, for what is open now;
- the **Alerts** page in the sidebar, which adds the history and three filters (state, severity, rule). The table
  says when an alert opened, how long it lasted once resolved, and who acknowledged it.

Acknowledging records that a person saw the problem; it does not close the alert. **Silence 24 h** stops the
webhook/mail message for a day and leaves the row visible. Only a check that no longer sees the problem resolves it,
so a flapping disk does not produce a message every five minutes. Administrators can also press **Check now**.

Delivery: one JSON webhook and one SMTP channel, each with its own minimum severity, configured in Settings → System.

![The Alerts page in demo mode: two open alerts, the filters and the actions](img/alerts-page.png)

## File Explorer

*Spec: [files](../modules/files.md)*

A root picker, a filter box, a breadcrumb bar and a table (Name, Size, Modified): folders open in the table, checkbox selection downloads as a ZIP, files upload from a file picker (an existing name asks before replacing), and clicking a text file opens the viewer/editor (Markdown, CSV, images, PDF, media and code previews included). Each row has a labelled **Actions ▾** menu (Open, Download, Extract ZIP on a `.zip`, Share this folder for administrators, Rename, Delete) that works with the keyboard too. Drag-and-drop, sortable columns and inline folder expansion are not there yet. Operations run as the **signed-in user's Linux account**, in a small file worker that `yubeos-priv` starts, so ordinary Linux permissions decide what the page can read and write; browsing is limited to the roots in `files.roots` (default `/mnt`), and a root that lists Linux `groups` is shown only to accounts in one of them (a `mode: ro` root is read-only; `yubeosctl doctor` lists the roots that are still open to everyone). In a packaged install the roots must be listed in `ReadWritePaths` of `yubeos-priv.service` for uploads to work: the package does it with `yubeosctl dropin` (re-run `sudo yubeosctl dropin --reload` after changing `files.roots`; see [files §6](../modules/files.md#6-as-built-notes-phase-4)).

![The File Explorer with a shared folder, its Share dialog and the activity tray](../images/files-explorer.png)

## Disk Manager

*Spec: [storage](../modules/storage.md)*

1. **Disks:** inventory with stable identity, editable alias and tags, SMART health, utilisation.
2. **Pools:** pool and vdev view, plan-and-confirm creation, scrub, export and destroy with the pool name typed back. Not implemented: replacing a failed disk from the page (A-M07).
3. **Datasets and snapshots:** dataset create/rename/set/destroy with quotas and compression, snapshot create/destroy/rollback, snapshot policies (hourly/daily/weekly with a keep count) and single-file restore from a snapshot. Not implemented: SMART self-test jobs (A-M06).
4. **Sharing:** SMB/NFS share definitions rendered into Yubeos-owned configuration files (`testparm`/`exportfs` on apply). The package adds the `include` line to `smb.conf` itself, and each user sets an SMB password on the same page (Samba does not use the Linux login password).

Safety rule: boot and in-use disks are never touched; destructive actions require a reviewed plan and step-up confirmation.

## Terminal

*Spec: [terminal](../modules/terminal.md)*

Multiple tabs, each a real login-like shell for your Linux user (correct `HOME` and groups), powered by xterm.js. Sessions survive page reloads: the server keeps the PTY alive and replays recent output when you reattach. From a remote origin, opening a terminal asks for step-up confirmation. On a screen narrower than 900 px a key bar appears under the tabs (Esc, Tab, ^C, ^D, ^Z and the four arrows) because a phone keyboard has no Escape or Control:

![The terminal on a phone-sized screen, with the key bar under the tabs](img/terminal-keys.png) Caveat: the shell is a child of the helper's sandbox, so in a packaged install `sudo` and writes in your home do not work yet (see [terminal §6](../modules/terminal.md#6-as-built-notes-phase-3)).

## Add-ons

*Spec: [addons](../modules/addons.md)*

An add-on is a Docker Compose application plus a small `addon.yaml` manifest (validated by [`schemas/addon.schema.json`](../../schemas/addon.schema.json)). The catalogue, the manifest preview and install/start/stop/restart/update/rollback/remove work; the permission declarations are shown and must be approved. Not implemented yet: a generated configuration form, dataset-backed storage mapping, port-conflict detection and allocation from `addons.portRange`, health waits, lifecycle jobs and the authenticated reverse proxy — each installed add-on opens as a **direct link** on its own hostname instead (see [addons §5](../modules/addons.md#5-ui-access-and-isolation-adr-0018)).

## Repo-Papers

*Spec: [repo-papers](../modules/repo-papers.md)*

Two views: **Repos** (the best repositories of the last 7/30/90/180 days, ranked by stars *and* growth) and **Papers** (important or widely discussed papers from reliable sources), both filterable by topic. Topics are saved queries (GitHub topics, keywords, languages, arXiv categories, minimum stars). The sources are **GitHub Search, arXiv and Hugging Face Daily Papers** (the daily list is blended into the arXiv papers by arXiv id as an attention signal). An administrator can switch each source on or off in the **Sources** panel (the switch is stored and the next refresh skips a disabled source, while its cached items stay), and it shows the last fetch and the last error per source. There is no Semantic Scholar or OpenAlex source. An optional GitHub token (`repopapers.githubTokenFile`) raises rate limits.

## Appearance ✅

*Spec: [appearance](../modules/appearance.md)*

Pick **Yubeos Blue, Light or Midnight** (or follow the system setting), choose the interface language (English / Italiano), or press **Customize this theme** to open the editor:

![Theme editor with live preview](img/14-appearance-editor.png)

- **Colours:** twelve tokens (background, surfaces, border, text, muted text, accent, text on accent, success, warning, danger, info). The editor warns when contrast drops below 4.5:1.
- **Typography:** interface and monospace fonts, base size 12–18 px, line height.
- **Shape:** corner radius and density.
- **Units:** network rates in bytes or bits per second, temperature in °C or °F.
- **Preview:** shown live inside the editor; **Save theme** applies it everywhere and adds it to your theme list.
- **Export / import:** themes are plain JSON validated with the same rules as [`schemas/theme.schema.json`](../../schemas/theme.schema.json); an invalid import lists exactly what is wrong.

Theme, custom themes, language and units are **saved to your account** and follow you to other browsers ([ADR-0020](../adr/0020-user-preferences.md)); the first time you sign in on a server with nothing saved, the settings already in your browser are uploaded. Design rule: components use only `var(--y-*)` tokens, enforced by `scripts/check-raw-colors.mjs` in `make lint`.

![Security page in Italian](img/15-security-italian.png)

## Security ✅

*Specs: [authentication](../AUTHENTICATION.md), [remote access](../REMOTE-ACCESS.md)*

Second factors (authenticator app, passkeys, recovery codes), devices and sessions, password change, and for administrators the remote-access checklist and lockdown switch, all in one page. See chapters [3](03-install-and-first-login.md#managing-factors-devices-and-sessions) and [4](04-remote-access.md#45-readiness-checklist-and-lockdown).

Next: [6. Commands and configuration reference](06-reference.md).
