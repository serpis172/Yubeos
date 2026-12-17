import { spawnSync } from "node:child_process";
import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { afterEach, describe, expect, it } from "vitest";

const script = resolve(__dirname, "../../../scripts/check-i18n.mjs");
const roots: string[] = [];

function tree(component: string): string {
  const root = mkdtempSync(join(tmpdir(), "yubeos-i18n-"));
  roots.push(root);
  const i18n = join(root, "web", "src", "i18n");
  mkdirSync(i18n, { recursive: true });
  writeFileSync(join(i18n, "en.ts"), `const en = { "x.label": "Label" } as const;\nexport default en;\n`);
  writeFileSync(join(i18n, "it.ts"), `import type { Dict } from "./en";\nconst it: Dict = { "x.label": "Etichetta" };\nexport default it;\n`);
  writeFileSync(join(root, "web", "src", "Component.tsx"), component);
  return root;
}

function gate(root: string) {
  return spawnSync(process.execPath, [script], { env: { ...process.env, YUBEOS_I18N_ROOT: root }, encoding: "utf8" });
}

describe("i18n gate", () => {
  afterEach(() => { while (roots.length) rmSync(roots.pop()!, { recursive: true, force: true }); });

  it("passes when every label goes through t()", () => {
    const root = tree(`const t = (k: string) => k;\nexport const C = () => <p>{t("x.label")}</p>;\n`);
    const r = gate(root);
    expect(r.status, r.stderr).toBe(0);
  });

  it("fails on a literal JSX label", () => {
    const root = tree(`export const C = () => <p>Hello world</p>;\n`);
    const r = gate(root);
    expect(r.status).toBe(1);
    expect(r.stderr).toContain(`JSX text "Hello world" is not translated`);
  });

  it("fails on a literal <option> label", () => {
    const root = tree(`export const C = () => <select><option value="a">English option</option></select>;\n`);
    const r = gate(root);
    expect(r.status).toBe(1);
    expect(r.stderr).toContain(`<option> label "English option" is not translated`);
  });
});
