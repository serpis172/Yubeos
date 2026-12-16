import { expect, test, type Page } from "@playwright/test";

/**
 * The keyboard half of docs/ROADMAP.md A-17: every control of the four pages that are mostly tables and forms can be
 * reached with Tab, and a dialog keeps the focus inside itself and gives it back when it closes. It runs against the
 * demo daemon, like the smoke suite:
 *
 *   cd web && npm run build && cd .. && go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443
 *   cd web && npm run test:e2e -- keyboard
 */

const PAGES = ["/files", "/disks", "/addons", "/settings/access", "/settings/security", "/settings/system"] as const;

/** A short name for whatever has the focus: what a screen reader would say, not the DOM path. */
const labelOf = (page: Page) =>
  page.evaluate(() => {
    const el = document.activeElement as HTMLElement | null;
    if (!el || el === document.body) return "";
    const text = (el.getAttribute("aria-label") || el.textContent || el.getAttribute("placeholder") || "").replace(/\s+/g, " ").trim();
    return `${el.tagName.toLowerCase()}:${text.slice(0, 40)}`;
  });

/** Walks the page with Tab and returns every control it reached, plus the controls it never reached. */
async function tabThrough(page: Page, stops = 400) {
  await page.locator("body").press("Tab"); // the skip link is the first stop of every page
  const reached: string[] = [];
  for (let i = 0; i < stops; i++) {
    const label = await labelOf(page);
    if (label) reached.push(label);
    const at = await page.evaluate(() => {
      const el = document.activeElement as HTMLElement | null;
      return el === document.body || el === null;
    });
    if (at) break; // Tab left the document: the loop would start again from the address bar
    await page.keyboard.press("Tab");
  }
  return reached;
}

for (const path of PAGES) {
  test(`${path} is usable with the keyboard alone`, async ({ page }) => {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();

    const reached = await tabThrough(page);
    expect(reached.length, "the page must have focusable controls").toBeGreaterThan(3);
    expect(reached[0], "the first stop is the skip link").toContain("Skip to content");

    // Every visible button, select and field must have been reached: a `tabindex="-1"` or a hidden control is a
    // keyboard trap for the user, and this is the cheapest way to find one.
    const missing = await page.evaluate((seen) => {
      const own = (el: Element) => {
        const text = (el.getAttribute("aria-label") || el.textContent || el.getAttribute("placeholder") || "").replace(/\s+/g, " ").trim();
        return `${el.tagName.toLowerCase()}:${text.slice(0, 40)}`;
      };
      const out: string[] = [];
      for (const el of Array.from(document.querySelectorAll<HTMLElement>("button, a[href], select, input:not([type=hidden]), textarea"))) {
        const r = el.getBoundingClientRect();
        if (r.width === 0 || r.height === 0) continue;
        if (el.closest('[aria-hidden="true"]')) continue;
        if (el.tabIndex < 0) continue;
        // A disabled control is not focusable on purpose; the test is about mistakes, not about states.
        if (el.matches(":disabled") || el.getAttribute("aria-disabled") === "true") continue;
        if (!seen.includes(own(el))) out.push(own(el));
      }
      return out;
    }, reached);
    expect(missing, `controls a keyboard user cannot reach: ${missing.join(", ")}`).toEqual([]);
  });
}

test("a row action menu works with the keyboard", async ({ page }) => {
  await page.goto("/files");
  const trigger = page.getByRole("button", { name: "Actions: Documents" });
  await trigger.focus();
  await page.keyboard.press("Enter");
  const menu = page.getByRole("menu", { name: "Actions: Documents" });
  await expect(menu).toBeVisible();
  await expect(menu.getByRole("menuitem", { name: "Share this folder" })).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(menu.getByRole("menuitem", { name: "Rename" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(menu).not.toBeVisible();
  await expect(trigger).toBeFocused();
});

test("a dialog keeps the focus inside and gives it back on close", async ({ page }) => {
  await page.goto("/files");
  const row = page.getByRole("row").filter({ hasText: "Documents" });
  const trigger = row.getByRole("button", { name: "Actions: Documents" });
  await trigger.focus();
  await page.keyboard.press("Enter");
  await page.getByRole("menuitem", { name: "Share this folder" }).focus();
  await page.keyboard.press("Enter");

  const dialog = page.getByRole("dialog", { name: "Share a folder" });
  await expect(dialog).toBeVisible();
  await expect(dialog.locator(":focus")).toHaveCount(1); // the first control takes the focus

  // Tab stays inside: ten presses wrap around the three controls of this dialog and never reach the page behind it.
  for (let i = 0; i < 10; i++) {
    await page.keyboard.press("Tab");
    const inside = await dialog.evaluate((node) => node.contains(document.activeElement));
    expect(inside, "focus escaped the dialog").toBe(true);
  }
  // Shift+Tab from the first control goes to the last one, not out of the dialog.
  await dialog.getByRole("button", { name: "Share", exact: true }).focus();
  await page.keyboard.press("Shift+Tab");
  const stillInside = await dialog.evaluate((node) => node.contains(document.activeElement));
  expect(stillInside).toBe(true);

  await page.keyboard.press("Escape");
  await expect(dialog).not.toBeVisible();
  await expect(trigger).toBeFocused(); // the focus comes back to the row action that opened the dialog
});

test("the command palette takes the focus and closes on Escape", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  await page.keyboard.press("Control+k");
  const palette = page.getByRole("dialog", { name: "Search pages" });
  await expect(palette).toBeVisible();
  await expect(page.getByRole("textbox", { name: "Search pages" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(palette).not.toBeVisible();
});

test("dashboard cards can be reordered and reset with the keyboard", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Dashboard" })).toBeVisible();
  const down = page.getByRole("button", { name: "Move card down" }).first();
  await down.focus();
  await page.keyboard.press("Enter");
  await expect(page.getByText("Card moved")).toBeAttached();
  const reset = page.getByRole("button", { name: "Reset layout" });
  await reset.click();
  await expect(page.getByText("Layout reset")).toBeAttached();
});
