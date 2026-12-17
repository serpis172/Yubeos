#!/usr/bin/env node
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

// YUBEOS_I18N_ROOT lets the gate test point it at a temporary tree (web/src/i18n/gate.test.ts).
const root = process.env.YUBEOS_I18N_ROOT || new URL("..", import.meta.url).pathname;
const i18n = join(root, "web/src/i18n");
const src = join(root, "web/src");

const keysOf = (file) => {
  const text = readFileSync(join(i18n, file), "utf8");
  return new Set([...text.matchAll(/"([A-Za-z0-9_.-]+)":\s*"/g)].map((m) => m[1]));
};

const en = keysOf("en.ts");
const it = keysOf("it.ts");
const problems = [];

for (const key of en) if (!it.has(key)) problems.push(`it.ts misses "${key}"`);
for (const key of it) if (!en.has(key)) problems.push(`en.ts misses "${key}" (only in it.ts)`);

// Tokens that are intentionally not translated: brand, symbols, units, punctuation, single glyphs.
const ALLOWLIST = new Set([
  "Yubeos", "Y", "⌘K", "⌘", "·", "—", "–", "…", "↑", "↓", "→", "←", "✓", "✗", "×",
  "v", "°C", "°F", "GHz", "W", "IOPS", "B", "KiB", "MiB", "GiB", "TiB", "PiB", "kB", "MB", "GB", "TB", "PB",
  "bit/s", "kbit/s", "Mbit/s", "Gbit/s", "Tbit/s", "B/s", "kB/s", "MB/s", "GB/s", "TB/s",
  "d", "h", "m", "g", "min", "s", "admin", "user", "DEMO", "custom", "Warning", "Critical",
  "Yubeos", "Yubeosd", "Promise", "w.ratio", "yubeosctl user add",
]);

function isAllowedLiteral(s) {
  const t = s.trim();
  if (!t) return true;
  if (ALLOWLIST.has(t)) return true;
  if (/^[\d\s.,:%°+\-/*()]+$/.test(t)) return true;
  if (/^[^A-Za-z]+$/.test(t)) return true;
  if (/^[A-Za-z0-9][A-Za-z0-9 .,!?'-]{0,2}$/.test(t)) return true;
  return false;
}

function checkLiterals(path, text) {
  const rel = relative(root, path);
  for (const m of text.matchAll(/<option\b[^>]*>([^<{]+)<\/option>/g)) {
    const label = m[1].trim();
    if (isAllowedLiteral(label)) continue;
    problems.push(`${rel}: <option> label "${label}" is not translated`);
  }
  for (const m of text.matchAll(/>([^<>\n{};()]+)</g)) {
    const node = m[1].trim();
    if (!node) continue;
    if (node.length > 60) continue;
    if (isAllowedLiteral(node)) continue;
    // Only plausible short labels: letters/spaces/punctuation, no code.
    if (!/^[A-Za-z][A-Za-z0-9 ,.!?\'’\-–—]*$/.test(node)) continue;
    if (!/[A-Za-z]{4,}/.test(node) && !/\s/.test(node)) continue;
    problems.push(`${rel}: JSX text "${node}" is not translated`);
  }
}

const walk = (dir) => {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) {
      if (name !== "i18n") walk(path);
      continue;
    }
    if (!/\.(ts|tsx)$/.test(name) || /\.test\.(ts|tsx)$/.test(name)) continue;
    const text = readFileSync(path, "utf8");
    for (const m of text.matchAll(/(?<![\w.$])t\(\s*"([A-Za-z0-9_.-]+)"/g)) {
      if (!en.has(m[1])) problems.push(`${relative(root, path)}: t("${m[1]}") has no key in en.ts`);
    }
    checkLiterals(path, text);
  }
};
walk(src);

if (problems.length > 0) {
  for (const p of problems) console.error(`i18n: ${p}`);
  console.error(`i18n: ${problems.length} problem(s)`);
  process.exit(1);
}
console.log(`i18n: ${en.size} keys in en and it, every t("…") literal resolves`);
