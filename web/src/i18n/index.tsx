import { useSyncExternalStore } from "react";
import type { Dict, Key } from "./en";

export type Lang = "en" | "it";
export const LANGS: { id: Lang; label: string }[] = [
  { id: "en", label: "English" },
  { id: "it", label: "Italiano" },
];

// Each dictionary is a dynamic import, so Vite emits one chunk per language and the browser downloads only the active
// one. `en.ts` still defines the key union (`Key`) and the `Dict` shape; a type-only import emits no runtime code.
const loaders: Record<Lang, () => Promise<{ default: Dict }>> = {
  en: () => import("./en"),
  it: () => import("./it"),
};
const KEY = "yubeos.lang";

function detect(): Lang {
  try {
    const saved = localStorage.getItem(KEY);
    if (saved === "en" || saved === "it") return saved;
  } catch { /* storage unavailable */ }
  return typeof navigator !== "undefined" && navigator.language?.toLowerCase().startsWith("it") ? "it" : "en";
}

let current: Lang = detect();
let dict: Dict | null = null;
let dictLang: Lang | null = null;
let switchId = 0;
// The language request that could not be downloaded (A-I21): kept so the app can show a message with Retry and keep
// the stored preference untouched.
let failed: Lang | null = null;
const listeners = new Set<() => void>();

function setFailed(l: Lang | null): void {
  if (failed === l) return;
  failed = l;
  listeners.forEach((fn) => fn());
}

function apply(l: Lang, d: Dict): void {
  current = l;
  dict = d;
  dictLang = l;
  try { localStorage.setItem(KEY, l); } catch { /* ignore */ }
  if (typeof document !== "undefined") document.documentElement.lang = l;
  setFailed(null);
  listeners.forEach((fn) => fn());
}

/**
 * Loads the active language before the first render (`main.tsx`); no other dictionary is fetched. When the active
 * chunk fails and the language is not English, the English dictionary is used as a safe fallback so the interface
 * stays usable, the failure is kept for the banner with Retry and the stored preference is not overwritten.
 */
export async function initI18n(): Promise<void> {
  if (dict && dictLang === current) return;
  const l = current;
  try {
    const mod = await loaders[l]();
    if (current !== l) return; // a language switch won while this chunk was loading
    dict = mod.default;
    dictLang = l;
    if (typeof document !== "undefined") document.documentElement.lang = l;
  } catch (err) {
    if (l === "en") throw err;
    const fallback = await loaders.en();
    current = "en";
    dict = fallback.default;
    dictLang = "en";
    if (typeof document !== "undefined") document.documentElement.lang = "en";
    setFailed(l);
  }
}

export function getLang(): Lang { return current; }

export const subscribeLang = (cb: () => void) => { listeners.add(cb); return () => listeners.delete(cb); };

export const hasKey = (k: string): k is Key => dict !== null && k in dict;

/**
 * Loads the requested dictionary on demand, then switches. It never rejects: when the chunk cannot be fetched the
 * current language stays active and the stored preference is unchanged.
 */
export async function setLang(l: Lang): Promise<boolean> {
  const id = ++switchId;
  if (l === current && dict) {
    try { localStorage.setItem(KEY, l); } catch { /* ignore */ }
    setFailed(null);
    return true;
  }
  let mod: { default: Dict };
  try {
    mod = await loaders[l]();
  } catch {
    setFailed(l);
    return false;
  }
  if (id !== switchId) return false; // a newer request superseded this one
  apply(l, mod.default);
  return true;
}

/** The language whose chunk failed to load, or null (A-I21). */
export function useI18nFailure(): Lang | null {
  return useSyncExternalStore((cb) => { listeners.add(cb); return () => listeners.delete(cb); }, () => failed);
}

/** Retries the download of the language that failed, then switches to it. */
export async function retryFailedLang(): Promise<boolean> {
  return failed ? setLang(failed) : true;
}

/**
 * The plural form of a count. The dictionary keeps the plain key as the "other" form and adds `key_one` (plus
 * `key_zero`, `key_two`, `key_few`, `key_many` where a language needs them); `Intl.PluralRules` picks the form for the
 * current language, so English "1 line / 3 lines" and Italian "1 riga / 3 righe" come from the same call site.
 */
function pluralKey(key: Key, count: number): Key {
  if (!dict) return key;
  const form = `${key}_${new Intl.PluralRules(current).select(count)}` as Key;
  return form in dict ? form : key;
}

/** Translate outside React (messages built in handlers). Prefer useT() in components so they re-render on change. */
export function t(key: Key, vars?: Record<string, string | number>): string {
  if (!dict) return key;
  const resolved = typeof vars?.count === "number" ? pluralKey(key, vars.count) : key;
  let s: string = dict[resolved] ?? dict[key] ?? key;
  if (vars) for (const [k, v] of Object.entries(vars)) s = s.split(`{${k}}`).join(String(v));
  return s;
}

/** Subscribes the component to language changes and returns t. */
export function useT(): typeof t {
  useSyncExternalStore((cb) => { listeners.add(cb); return () => listeners.delete(cb); }, getLang);
  return t;
}

export function useLang(): [Lang, (l: Lang) => Promise<boolean>] {
  const l = useSyncExternalStore((cb) => { listeners.add(cb); return () => listeners.delete(cb); }, getLang);
  return [l, setLang];
}

export type { Key };
