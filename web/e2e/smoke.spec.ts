import { expect, test } from "@playwright/test";
import { readFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const zipFixture = path.join(here, "fixtures", "smoke.zip");

/** A name that does not collide with an earlier run: the demo keeps its state directory between runs. */
const unique = (prefix: string, suffix = ""): string => `${prefix}-${Date.now()}${suffix}`;

test("the dashboard renders without a page error", async ({ page }) => {
  const errors: string[] = [];
  page.on("pageerror", (err) => errors.push(String(err)));
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  expect(errors).toEqual([]);
});

test("loads only the active language and fetches the other one on switch", async ({ page }) => {
  const prefs = { theme: "system", language: "en", units: "bytes", temperature: "c", customThemes: [], updatedAt: 0 };
  // Keep this case independent from the demo's saved preferences and from earlier runs.
  await page.route("**/api/v1/me/preferences", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(prefs) }),
  );
  const scripts: string[] = [];
  page.on("request", (req) => {
    if (req.resourceType() === "script") scripts.push(new URL(req.url()).pathname);
  });
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  expect(scripts.some((p) => /\/en-[^/]+\.js$/.test(p))).toBe(true);
  expect(scripts.some((p) => /\/it-[^/]+\.js$/.test(p))).toBe(false);

  await page.getByLabel("Language").selectOption("it");
  await expect(page.getByRole("link", { name: "Esplora file" })).toBeVisible();
  expect(scripts.some((p) => /\/it-[^/]+\.js$/.test(p))).toBe(true);
});

test("a blocked language chunk keeps the UI usable and offers a retry (A-I21)", async ({ page }) => {
  const prefs = { theme: "system", language: "it", units: "bytes", temperature: "c", customThemes: [], updatedAt: 0 };
  await page.route("**/api/v1/me/preferences", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(prefs) }),
  );
  await page.addInitScript(() => localStorage.setItem("yubeos.lang", "it"));
  const blockIt = (route: { abort: () => Promise<void> }) => route.abort();
  await page.route(/\/it-[^/]+\.js$/, blockIt);
  await page.goto("/");
  // The English fallback renders the app and the banner explains what failed, with a Retry button.
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  const banner = page.getByRole("alert").filter({ hasText: /Could not load the language/ });
  await expect(banner).toBeVisible();
  await page.unroute(/\/it-[^/]+\.js$/, blockIt);
  await banner.getByRole("button", { name: "Retry" }).click();
  await expect(page.getByRole("link", { name: "Esplora file" })).toBeVisible();
  await expect(banner).toHaveCount(0);
});

test("shows the static boot placeholder while the language chunk loads (A-E17)", async ({ page }) => {
  const prefs = { theme: "system", language: "en", units: "bytes", temperature: "c", customThemes: [], updatedAt: 0 };
  await page.route("**/api/v1/me/preferences", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(prefs) }),
  );
  let release!: () => void;
  const held = new Promise<void>((resolve) => { release = resolve; });
  const delay = async (route: { continue: () => Promise<void> }) => { await held; await route.continue(); };
  await page.route(/\/en-[^/]+\.js$/, delay);
  await page.goto("/", { waitUntil: "domcontentloaded" });
  await expect(page.locator("[data-boot-skeleton]")).toBeVisible();
  release();
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  await expect(page.locator("[data-boot-skeleton]")).toHaveCount(0);
});

test("all 14 pages render in Italian when that language is selected (A-I16)", async ({ page }) => {
  test.setTimeout(60_000);
  const prefs = { theme: "system", language: "it", units: "bytes", temperature: "c", customThemes: [], updatedAt: 0 };
  await page.route("**/api/v1/me/preferences", (route) =>
    route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify(prefs) }),
  );
  await page.addInitScript(() => localStorage.setItem("yubeos.lang", "it"));
  const pages: [string, string][] = [
    ["/", "Dashboard"],
    ["/files", "Esplora file"],
    ["/disks", "Gestione dischi"],
    ["/terminal", "Terminale"],
    ["/addons", "Add-on"],
    ["/repo-papers", "Repo-Papers"],
    ["/vms", "Macchine virtuali"],
    ["/alerts", "Avvisi"],
    ["/sharing", "Condivisione"],
    ["/settings/appearance", "Aspetto"],
    ["/settings/security", "Sicurezza"],
    ["/settings/access", "Accessi"],
    ["/settings/system", "Sistema"],
    ["/audit", "Registro audit"],
  ];
  for (const [route, heading] of pages) {
    await page.goto(route);
    await expect(page.getByRole("heading", { level: 1, name: heading })).toBeVisible();
  }
});

test("the command palette opens a page", async ({ page }) => {
  await page.goto("/");
  // The shortcut is a document listener that the shell installs on mount: press only after the page is there.
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  await page.keyboard.press("Control+k");
  const search = page.getByRole("textbox", { name: "Search pages" });
  await search.fill("files");
  await search.press("Enter");
  await expect(page).toHaveURL(/\/files$/);
  await expect(page.getByRole("heading", { name: "File Explorer" })).toBeVisible();
});

test("a ZIP is uploaded and extracted from the explorer", async ({ page }) => {
  await page.goto("/files");
  const name = unique("smoke", ".zip");
  const dest = unique("unzipped");

  await page.setInputFiles('input[type="file"]', { name, mimeType: "application/zip", buffer: readFileSync(zipFixture) });
  const row = page.getByRole("row").filter({ hasText: name });
  await expect(row).toBeVisible();

  page.once("dialog", (dialog) => dialog.accept(dest));
  await row.getByRole("button", { name: `Actions: ${name}` }).click();
  await page.getByRole("menuitem", { name: "Extract ZIP" }).click();

  // The extracted folder appears in the listing; opening it shows the archive's own member.
  const folder = page.getByRole("row").filter({ hasText: dest });
  await expect(folder).toBeVisible();
  await folder.getByRole("button", { name: dest, exact: true }).click();
  await expect(page.getByRole("row").filter({ hasText: "smoke.txt" })).toBeVisible();
});

test("a folder is shared from the explorer", async ({ page }) => {
  await page.goto("/files");
  const row = page.getByRole("row").filter({ hasText: "Documents" });
  await row.getByRole("button", { name: "Actions: Documents" }).click();
  await page.getByRole("menuitem", { name: "Share this folder" }).click();

  const dialog = page.getByRole("dialog", { name: "Share a folder" });
  await expect(dialog).toBeVisible();
  const share = unique("smoke-share");
  await dialog.getByLabel("Share name").fill(share);
  await dialog.getByRole("button", { name: "Share", exact: true }).click();
  await expect(dialog.getByRole("status")).toContainText(share);
});

test("an installed add-on offers a rollback", async ({ page }) => {
  await page.goto("/addons");
  await expect(page.getByRole("button", { name: "Roll back" }).first()).toBeVisible();
});

test("a repo-papers source can be switched off and on", async ({ page }) => {
  await page.goto("/repo-papers");
  await page.getByRole("button", { name: "Sources" }).click();
  const panel = page.getByLabel("Sources", { exact: true });
  await expect(panel).toBeVisible();
  await panel.getByRole("button", { name: "Disable" }).first().click();
  await expect(panel.getByRole("button", { name: "Enable" }).first()).toBeVisible();
  // Leave the demo as it was found.
  await panel.getByRole("button", { name: "Enable" }).first().click();
  await expect(panel.getByRole("button", { name: "Disable" }).first()).toBeVisible();
});

test("the recordings panel opens", async ({ page }) => {
  await page.goto("/terminal");
  await page.getByRole("button", { name: "Recordings" }).click();
  const dialog = page.getByRole("dialog", { name: "Recordings" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText(/No recording yet|Session recording is off/);
});

test("the activity tray runs a backup", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Activity" }).click();
  const tray = page.getByRole("dialog", { name: "Long-running work" });
  await expect(tray).toBeVisible();
  await tray.getByRole("button", { name: "Write a backup now" }).click();
  await expect(tray.getByRole("listitem").filter({ hasText: "backup" }).first()).toBeVisible();
});
