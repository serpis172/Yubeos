#!/usr/bin/env node
/**
 * Bundle budget for the web build (docs/ROADMAP.md A-14). `npm run build` must have run first.
 *
 * The initial chunk is what every visitor downloads before the first page paints, so it has the tight budget; a
 * lazily loaded page may be bigger. Sizes are gzip, which is what the server sends.
 */
import { readdirSync, readFileSync } from "node:fs";
import { gzipSync } from "node:zlib";

const dir = process.argv[2] ?? "dist/assets";
const budget = { initial: 150, chunk: 400 }; // kB, gzip

let files;
try {
  files = readdirSync(dir).filter((f) => f.endsWith(".js"));
} catch {
  console.error(`check-bundle: ${dir} not found — run "npm run build" first`);
  process.exit(2);
}

const rows = files
  .map((name) => {
    const gz = gzipSync(readFileSync(`${dir}/${name}`)).length / 1000;
    return { name, gz, initial: name.startsWith("index-") };
  })
  .sort((a, b) => b.gz - a.gz);

let over = 0;
for (const row of rows) {
  const limit = row.initial ? budget.initial : budget.chunk;
  const bad = row.gz > limit;
  if (bad) over++;
  console.log(`${bad ? "FAIL" : "ok  "} ${row.name.padEnd(48)} ${row.gz.toFixed(1).padStart(6)} kB gz  (limit ${limit})`);
}
if (over > 0) {
  console.error(`\ncheck-bundle: ${over} chunk(s) over budget`);
  process.exit(1);
}
console.log(`\ncheck-bundle: ${rows.length} chunks within budget (initial ${budget.initial} kB gz)`);
