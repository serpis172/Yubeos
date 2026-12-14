#!/usr/bin/env node
// i18n gate (docs/ROADMAP.md A-15, docs/TESTING.md §5).
//
// Fails when a `t("…")` literal in the front-end has no key in `en.ts`, or when `it.ts` and `en.ts` do not hold the same
// keys. The Vitest suite checks parity too; this runs in `npm run lint`, so a missing key fails the `web` CI job before a
// page renders `undefined` in front of the user.
//
// Dynamic keys (`t(`nav.${id}` as Key)`) cannot be checked here: those lists come from one typed union, so the type
// system covers them.
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";

const root = new URL("..", import.meta.url).pathname;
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
  }
};
walk(src);

if (problems.length > 0) {
  for (const p of problems) console.error(`i18n: ${p}`);
  console.error(`i18n: ${problems.length} problem(s)`);
  process.exit(1);
}
console.log(`i18n: ${en.size} keys in en and it, every t("…") literal resolves`);
