import { useEffect, useState } from "react";
import { NavLink, Outlet } from "react-router-dom";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAddons } from "../addons/useAddons";
import { useMe } from "../auth/useMe";
import { ApiError, getSystemInfo, logout, setCsrfToken } from "../lib/client";
import { ALL_TOPICS, useEvents, useEventsConnected } from "../lib/events";
import { hardNavigate } from "../lib/navigate";
import { LANGS, useLang, useT, type Key } from "../i18n";
import { PRESETS } from "../theme/engine";
import { useTheme } from "../theme/useTheme";
import { JobsTray } from "../jobs/JobsTray";
import { CommandPalette } from "./CommandPalette";
import { Icon } from "./Icon";
import { navGroups } from "./nav";
import styles from "./Shell.module.css";

/** Re-exported for tests and public/theme-init.js parity: see src/theme/engine.ts. */
export { resolveTheme } from "../theme/engine";

function formatUptime(seconds: number): string {
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  return d > 0 ? `${d}d ${h}h` : `${h}h ${Math.floor((seconds % 3600) / 60)}m`;
}

export function Shell() {
  const qc = useQueryClient();
  const connected = useEventsConnected(ALL_TOPICS);
  const info = useQuery({
    queryKey: ["system-info"],
    queryFn: ({ signal }) => getSystemInfo(signal),
    refetchInterval: connected ? false : 30_000, // the stream is the normal path; the poll covers a closed socket
    retry: false,
  });
  useEvents(ALL_TOPICS, () => { void qc.invalidateQueries({ queryKey: ["system-info"] }); });
  const me = useMe();
  const t = useT();
  const addons = useAddons();
  const installed = (addons.data?.items ?? []).filter((a) => a.sidebar && a.url);
  const { choice, custom, setChoice } = useTheme();
  const [lang, setLang] = useLang();
  	const [menuOpen, setMenuOpen] = useState(false);
	const [paletteOpen, setPaletteOpen] = useState(false);
	

  // The drawer closes on navigation (every link closes it) and on Escape.
	// Ctrl/Cmd-K opens the palette from anywhere in the shell.
	useEffect(() => {
		const onKey = (e: KeyboardEvent) => {
			if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
				e.preventDefault();
				setPaletteOpen((o) => !o);
			}
		};
		document.addEventListener("keydown", onKey);
		return () => document.removeEventListener("keydown", onKey);
	}, []);
  useEffect(() => {
    if (!menuOpen) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === "Escape") setMenuOpen(false); };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [menuOpen]);

  const err = info.error instanceof ApiError ? info.error : null;
  // Panels an administrator switched off are hidden from the navigation; the API refuses them anyway.
  const allowedModules = me.data?.modules;
  const visibleGroups = navGroups.map((group) => ({
    ...group,
    items: group.items.filter((item) =>
      (!item.module || !allowedModules || allowedModules.includes(item.module)) &&
      (!item.admin || me.data?.role === "admin")),
  }));

  async function signOut() {
    try { await logout(); } finally {
      setCsrfToken("");
      qc.clear();
      hardNavigate("/");
    }
  }

  return (
    <div className={styles.shell}>
      <a className={styles.skip} href="#main">{t("shell.skip")}</a>

      <nav id="main-nav" aria-label={t("shell.mainNav")} className={`${styles.sidebar} ${menuOpen ? styles.sidebarOpen : ""}`}>
        <div className={styles.brand}>
          <span className={styles.logo} aria-hidden="true">Y</span>
          Yubeos
        </div>
        {visibleGroups.map((group) => (
          <div key={group.id} className={styles.group}>
            {group.items.map((item) => (
              <NavLink key={item.id} to={item.to} end={item.to === "/"} onClick={() => setMenuOpen(false)}
                       className={({ isActive }) => `${styles.link} ${isActive ? styles.active : ""}`}>
                <Icon name={item.icon} />
                {t(`nav.${item.id}` as Key)}
              </NavLink>
            ))}
          </div>
        ))}
        {installed.length > 0 && (
          <div className={styles.group}>
            {installed.map((a) => (
              <a key={a.id} className={styles.link} href={a.url} target="_blank" rel="noopener noreferrer" onClick={() => setMenuOpen(false)}>
                <Icon name="puzzle" />
                {a.name}
              </a>
            ))}
          </div>
        )}
      </nav>
      {menuOpen && <div className={styles.backdrop} onClick={() => setMenuOpen(false)} aria-hidden="true" />}

      <header className={styles.topbar}>
        <button type="button" className={styles.menuButton} aria-label={menuOpen ? t("shell.menuClose") : t("shell.menuOpen")}
                aria-expanded={menuOpen} aria-controls="main-nav" onClick={() => setMenuOpen((o) => !o)}>
          <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
            <path d="M4 6h16M4 12h16M4 18h16" />
          </svg>
        </button>

        {info.data ? (
          <>
            <span className={styles.meta}>{t("shell.host")} <b>{info.data.hostname}</b></span>
            <span className={`${styles.meta} ${styles.hideSm}`}>{t("shell.uptime")} <b>{formatUptime(info.data.uptimeSeconds ?? 0)}</b></span>
            <span className={`${styles.meta} ${styles.hideSm}`}>v{info.data.version}</span>
            {info.data.demoMode && <span className={styles.demo}>DEMO</span>}
          </>
        ) : err ? (
          <span className={`${styles.meta} ${styles.error}`} role="status">
            {err.status === 401 ? t("shell.notSignedIn")
              : err.status === 0 ? t("shell.unreachable")
              : t("shell.serverError", { status: err.status })}
            {err.status !== 401 && (
              <button type="button" className={styles.retry} onClick={() => void info.refetch()}>{t("shell.retry")}</button>
            )}
          </span>
        ) : null}

        		<span className={styles.spacer} />
		<JobsTray />
		<button type="button" className={styles.paletteTrigger} aria-label={`${t("shell.palette")} ⌘K`}
				title={t("shell.palette")} onClick={() => setPaletteOpen(true)}>
			⌘K
		</button>
		{me.data && (
          <span className={styles.meta}>
            <b>{me.data.username}</b> ({me.data.role})
            <button type="button" className={styles.retry} onClick={() => void signOut()}>{t("shell.signOut")}</button>
          </span>
        )}
        <select className={styles.select} value={lang} onChange={(e) => void setLang(e.target.value as "en" | "it")} aria-label={t("shell.language")}>
          {LANGS.map((l) => <option key={l.id} value={l.id}>{l.label}</option>)}
        </select>
        <select className={styles.select} value={choice} onChange={(e) => setChoice(e.target.value)} aria-label={t("shell.theme")}>
          <option value="system">{t("shell.themeSystem")}</option>
          {PRESETS.map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
          {custom.map((c) => <option key={c.id} value={`custom:${c.id}`}>{c.name}</option>)}
        </select>
      </header>

      <main id="main" tabIndex={-1} className={styles.main}>
        		<Outlet />
		</main>
		<CommandPalette items={visibleGroups.flatMap((g) => g.items)} open={paletteOpen} onClose={() => setPaletteOpen(false)} />
		</div>
	);
}
