# UI Design

Visual language: **TrueNAS-inspired** — persistent left sidebar, top bar with system context, card-based dashboard, dense data tables, a single strong accent colour. The look is fully token-driven ([Appearance](modules/appearance.md)). The original hand-drawn sketches are the functional source of truth for layout; this document turns them into a spec.

## 1. Application shell

```
┌──────────────┬──────────────────────────────────────────────────────────────────────┐
│ [logo] Yubeos│ hostname · uptime · ⚠ alerts · 🎨 theme · user ▾                       │ top bar 56px
├──────────────┼──────────────────────────────────────────────────────────────────────┤
│ Dashboard    │                                                                        │
│ File Explorer│                           page content                                 │
│ Disk Manager │            (max-width token, cards on 12-col grid)                     │
│ Terminal     │                                                                        │
│ ──────────── │                                                                        │
│ Add-ons      │                                                                        │
│ Repo-Papers  │                                                                        │
│ ──────────── │                                                                        │
│  ▸ Add-on 1  │  ← installed add-ons (dynamic, from /addons where sidebar=true)        │
│  ▸ Add-on 2  │                                                                        │
│ ──────────── │                                                                        │
│ Settings     │  Appearance · Security · System                                        │
└──────────────┴──────────────────────────────────────────────────────────────────────┘
```

- Sidebar: 248 px (token), collapsible to 64 px icons, groups separated as in the sketch (core sections · Add-ons & Repo-Papers · installed add-ons · settings). Active item highlighted with accent bar. **As built:** the core group also lists Alerts, Sharing and Virtual Machines, and Settings lists Appearance, Security, Access, Audit log and System (`web/src/shell/nav.ts`). **Not implemented:** the `g d` / `g f` / `g k` / `g t` shortcuts and the `?` help overlay (planned in A-17).
- Mobile (< 900 px): sidebar becomes a drawer; cards stack; File Explorer becomes list view; the Terminal shows an on-screen key bar below the tab strip (Esc, Tab, ^C, ^D, ^Z and the four arrows — A-M12, since 2026-12-12).
- Global: command palette (`Ctrl/Cmd-K`) to jump to every visible section (`CommandPalette.tsx`).

## 2. Page specifications (from the sketches)

### Dashboard
Row 1 — CPU cards: 1…N packages (name, `TOT n CORE`, util, temp, power, line chart); the third sketch card is the **per-core heat grid**.
Row 2 — RAM (gauge + chart) left, Network cards (per NIC; `67 MB/s`, `1 GbE`) right.
Row 3 — GPU strip(s): name, core, temp, VRAM, power.
Row 4 — Disk widgets (Disk 1, Disk 2 …) using aliases from Disk Manager.
Details: [dashboard](modules/dashboard.md).

### File Explorer
Breadcrumb → table (Name · Date · Type [+ Size]) with expandable folder rows → bottom action bar: **Upload**, **Download** (+ New folder, Rename, Delete in toolbar/context menu). **As built:** Name · Size · Modified, root picker, filter, toolbar at the top (New folder, New file, Upload, Download as ZIP), checkbox multi-select, folders open in the table instead of expanding inline, and a labelled **Actions ▾** menu per row (Open, Download, Extract ZIP, Share this folder, Rename, Delete). No drag-and-drop, sortable headers or virtualisation yet. Details: [files](modules/files.md).

### Disk Manager
Two-pane: disk list (left, "DISKS") and detail (right): editable name ✎ with hover card, attribute table (Type · Capacity · Occupied · Pool · Tag), **Health / Utilisation & Status** panel, then tabs **Pools · RAID · Sharing**. Details: [storage](modules/storage.md).

### Terminal
Tab strip + full-height xterm area; `+` new tab; status chip (connected / reconnecting / exited). Details: [terminal](modules/terminal.md).

### Add-ons
Segmented control **Installed | Catalogue | Settings(catalogues)**; catalogue grid with search/category; install dialog shows permissions & config form. Installed add-ons: status chip, start/stop/restart, update badge, logs drawer, open UI.

### Repo-Papers
Tabs **Repos | Papers | Topics | Sources**; window selector (7 d / 30 d / 90 d / 180 d) and topic chips as a sticky filter bar. Details: [repo-papers](modules/repo-papers.md).

### Appearance
Left: preset list + "My themes"; centre: live editor (colour pickers with contrast badges, font selectors, sliders); right: live preview pane (mini dashboard). Details: [appearance](modules/appearance.md).

## 3. Component inventory (`web/src/components`) — built

**Status 2026-12-14 (A-13):** `web/src/components` holds 22 component modules: the three A-16 ones (`Skeleton`, `LoadError`, `Toast`/`ToastProvider`), plus `Card`, `Badge`, `EmptyState`, `Breadcrumb`, `Field`, `Tabs`, `Tooltip`, `HoverCard`, `Dialog`, `ConfirmDialog`, `Drawer`, `StatTile`, `Gauge`, `Sparkline`/`TimeChart`, `DataTable`, `TreeRow`, `CoreHeatGrid` and `JobProgress` (and `Menu` since 2026-12-16, A-E10). `Dialog`, `ConfirmDialog` and `Drawer` reuse `useFocusTrap` (A-17). A barrel (`index.ts`) exports all of them. Tokens only (`--y-*`), typed props, and smoke tests in `components.test.tsx`. `ShareFolder`, the Add-ons modals, the terminal recordings panel and the step-up dialog now use the shared `Dialog`; the audit and add-on ports tables use the shared `DataTable`. The duplicated backdrop/modal CSS was removed. The Files, Access and Alerts tables use the shared `DataTable` too, and the file viewer, VM console and command palette use the shared `Dialog` (a caller header, a `top` placement and a `bare` panel were added for them). The System page shows its six facts as a definition list. **Status 2026-12-16 (A-13 finish):** every status pill on Repo-Papers, Add-ons, Sharing, Disks, VMs, Dashboard, Alerts, Security and Audit uses `Badge`, and every form field on the pages and the auth screens uses `Field`, which now carries the input/select/textarea styles. The per-page `.pill`, `.field` and colour-pill CSS is gone from `Page.module.css` and `Dashboard.module.css`. **Status 2026-12-16 (A-E10):** `Menu` joins the library — a labelled `Actions ▾` trigger with a portal `role="menu"` (`menuitem`, 34 px), full arrow/Home/End/PageDown/PageUp/Escape/Tab keyboard handling, focus return and dismissal on outside pointer, wheel, touch scroll, resize or focus leaving. It replaced the icon-only row buttons in `FilesPage` and the `.iconButton` class was removed from `Page.module.css`.

Each component has typed props, tokens only and smoke tests in `components.test.tsx` (18 cases). **Not built:** Storybook stories and screenshot visual regression (TD-011), a virtualised or sortable `DataTable`, schema-driven `Form*` controls, `ColorField`/`FontField`, a shared `CommandPalette` component (the palette is still a page component) and `Badge/StatusChip` as separate names (`Badge` covers both). Charts are hand-rolled token-aware SVG; there is no uPlot wrapper. **Status 2026-12-17 (A-I19):** the dashboard cards use the shared primitives — `MetricCard` wraps `Card`, the shared `Gauge` (`role="meter"`, `max`, `children`), `StatTile` (with a `plain` variant) and `CoreHeatGrid` (with `label`/`titles` and contrast-safe mid/warm cells); only the SVG chart primitives (`LineChart`, `Bar`, `StackedBar`) stay dashboard-specific.

## 4. Interaction principles

1. **Never act on stale data:** destructive flows re-fetch and show the *plan* first.
2. **Long tasks are visible:** every job of the registry (snapshot-policy apply, backups) appears in the global Jobs tray of administrators with progress and state; operations that are still synchronous show their own pending state.
3. **Everything degrades:** each card has loading, empty, error and "capability missing" states.
4. **Copyable truth:** commands equivalent to GUI actions are shown (e.g. the `zpool create …` plan) — the GUI teaches, it doesn't hide.
5. **Consistent confirmations:** irreversible = typed confirmation (+ password step-up for destructive class); an undo toast is not implemented (toasts announce the end of a job).
6. **Reachable by pointer and by keyboard:** every control is at least 32 × 32 px, a dialog keeps the focus inside itself and returns it on close, and a page is usable with Tab alone (`web/e2e/keyboard.spec.ts`).

## 5. Internationalisation and formatting

`en` (source) and `it` shipped in 1.0; `Intl` for numbers, dates and units; no string concatenation for sentences; CI fails on a missing key (`scripts/check-i18n.mjs`).

**As built, 2026-12-16 — i18next is not adopted, and this is a documented exception.** The dictionary is hand-rolled (`web/src/i18n`): a typed key union means a missing translation is a compile error, `t()` picks the plural form with `Intl.PluralRules` (`key` is the "other" form, `key_one` the singular), and the key gate runs inside `npm run lint`. Since A-E08 each dictionary is a dynamic import in its own chunk: `initI18n()` loads only the active language before the first render, so an Italian user never sees English, and `setLang()` downloads the other dictionary only when the user switches. The initial chunk is **118.4 kB gzip**; the active dictionary adds 13.7 kB (`en`) or 14.7 kB (`it`), still inside the 150 kB initial budget, and i18next core (~12 kB gzip) plus an asynchronous `t()` would not improve that. While that chunk loads, `index.html` shows a static skeleton (`[data-boot-skeleton]`) so the first paint is not blank (A-E17); if the chunk fails the app falls back to English, shows a banner with Retry and keeps the stored preference (A-I21). The key gate (`scripts/check-i18n.mjs` plus `web/src/i18n/gate.test.ts`) flags untranslated JSX text and `<option>` labels as well as `t("…")` literals (A-I16), with brand and unit tokens allow-listed.

## 6. Performance budgets

**Enforced by `scripts/check-bundle.mjs` (`npm run size`, CI `web` job):** initial JS ≤ 150 kB gzip — measured **118.4 kB gzip** on 2026-12-16 (`index-*.js`) — and each lazy chunk ≤ 400 kB gzip (largest: `xterm` 67.9 kB gzip; 21 chunks within budget). The active language is an extra chunk of 13.7 kB (`en`) or 14.7 kB (`it`) gzip, so a first visit downloads about 132–133 kB gzip of JS. Initial CSS is about 6.65 kB gzip (measured 2026-12-12).

**Targets not yet measured:** charts redraw ≤ 4 ms/frame at 8 series; WS frames batched to one React commit per animation frame; tables virtualised (files are paged server-side, other tables are not virtualised); Lighthouse performance ≥ 90 (desktop, LAN). The dashboard cards subscribe individually and pause while the tab is hidden (A-E14); the first paint shows the static boot skeleton while the language chunk loads (A-E17). The earlier “shell ≤ 400 KB / module ≤ 150 KB” figures were the design intent and are superseded by the gate above.

## 7. Browser support

Last 2 versions of Chrome, Edge, Firefox, Safari (desktop + mobile). Features used: CSS custom properties, container queries, `:has()`, WebSocket, `fetch` streams, `File System Access` (optional enhancement only).
