import { expect, test, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

/**
 * Accessibility gate (docs/ROADMAP.md A-17/A-M11): every page of the demo is scanned with axe-core, in the dark preset
 * and in the light one, and the run fails on a serious or critical violation. The axe build comes from the
 * `axe-core` dev dependency, injected into the page, so the check runs against the same bundle a user gets.
 *
 *   cd web && npm run build && cd .. && go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443
 *   cd web && npm run test:e2e -- a11y
 */
// The strict CSP of the daemon (`script-src 'self'`) refuses an inline script, so this spec lifts it for the scan only.
// Nothing else changes: the page under test is the shipped bundle, served by yubeosd.
test.use({ bypassCSP: true });

const here = path.dirname(fileURLToPath(import.meta.url));
const axeSource = readFileSync(path.join(here, "..", "node_modules", "axe-core", "axe.min.js"), "utf8");

const PAGES = [
  { path: "/", name: "Dashboard" },
  { path: "/alerts", name: "Alerts" },
  { path: "/files", name: "File Explorer" },
  { path: "/disks", name: "Disk Manager" },
  { path: "/sharing", name: "Sharing" },
  { path: "/vms", name: "Virtual Machines" },
  { path: "/addons", name: "Add-ons" },
  { path: "/repo-papers", name: "Repo-Papers" },
  { path: "/terminal", name: "Terminal" },
  { path: "/audit", name: "Audit" },
  { path: "/settings/access", name: "Access" },
  { path: "/settings/security", name: "Security" },
  { path: "/settings/system", name: "System" },
  { path: "/settings/appearance", name: "Appearance" },
] as const;

const THEMES = [
  { id: "yubeos-blue", name: "dark" },
  { id: "yubeos-light", name: "light" },
] as const;

type Violation = { id: string; impact: string | null; help: string; nodes: { target: string[]; html: string }[] };

/** Runs axe on the loaded page and returns the serious and critical findings only. */
async function scan(page: Page): Promise<Violation[]> {
  await page.addScriptTag({ content: axeSource });
  const result = (await page.evaluate(async () => {
    const axe = (window as unknown as { axe: { run: (ctx: Document, opts: unknown) => Promise<{ violations: unknown }> } }).axe;
    return axe.run(document, {
      runOnly: { type: "tag", values: ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"] },
    });
  })) as { violations: Violation[] };
  return result.violations.filter((v) => v.impact === "serious" || v.impact === "critical");
}

/** The palette writes the theme choice through the shell, which also saves it for the next page load. */
async function useTheme(page: Page, id: string) {
  // The shell hides its theme select below 1180 px; the Appearance page select works at every width.
  await page.goto("/settings/appearance");
  await page.locator("#theme-select").selectOption(id);
  await expect(page.locator("html")).toHaveAttribute("data-theme", id);
}

for (const theme of THEMES) {
  test(`no serious accessibility violation in the ${theme.name} theme`, async ({ page }) => {
    test.setTimeout(120_000);
    await useTheme(page, theme.id);
    const findings: string[] = [];
    for (const target of PAGES) {
      await page.goto(target.path);
      await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
      for (const v of await scan(page)) {
        const where = v.nodes.slice(0, 3).map((n) => n.target.join(" ")).join(" | ");
        findings.push(`${theme.name} ${target.name}: ${v.id} (${v.impact}) ${v.help} → ${where}`);
      }
    }
    expect(findings, findings.join("\n")).toEqual([]);
  });
}
