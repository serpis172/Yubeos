import { expect, test, type Page } from "@playwright/test";

/**
 * Visual baselines and mobile layout gate (docs/ROADMAP.md A-M17). The five key pages are captured at both project
 * viewports (1280x720 desktop, 390x844 mobile) and compared against the images stored next to this file
 * (`visual.spec.ts-snapshots/`). A layout change makes the run fail until the baseline is updated on purpose:
 *
 *   npx playwright test visual --update-snapshots
 *
 * The pages are fed deterministic fixture responses (metrics, files, alerts, preferences) and a silent WebSocket, so
 * a baseline never changes just because the demo clock or the mock hardware moved. Every page is also checked for
 * horizontal overflow, which is the mobile failure this suite guards against.
 */

const PREFS = { theme: "yubeos-blue", language: "en", units: "bytes", temperature: "c", customThemes: [], updatedAt: 0 };
const ROOT = { id: "files", label: "Files", path: "/srv/files", readOnly: false, level: "write" };
const CATALOG = {
  series: [],
  devices: [
    { kind: "cpu", id: "0", label: "Xeon Silver 4314", props: { cores: 2, threads: 4, logical: [0, 1, 2, 3] } },
    { kind: "net", id: "eth0", label: "eth0", props: { up: true, speedBitsPerSec: 10_000_000_000 } },
    { kind: "gpu", id: "0", label: "NVIDIA RTX 3090", props: {} },
    { kind: "disk", id: "sda", label: "WDC Red 14TB", props: { type: "hdd", capacityBytes: 14_000_519_643_136 } },
  ],
  providers: [{ name: "rapl", ok: false, reason: "RAPL requires the privileged helper" }],
};
const VALUES = {
  "cpu.0.util": 42, "cpu.0.temp": 61.4, "cpu.0.freq": 2.4e9, "cpu.core.0.util": 90, "cpu.core.1.util": 10,
  "cpu.core.2.util": 50, "cpu.core.3.util": 0, "mem.total": 64 * 1024 ** 3, "mem.used": 12 * 1024 ** 3,
  "mem.cache": 6 * 1024 ** 3, "mem.arc": 20 * 1024 ** 3, "mem.free": 26 * 1024 ** 3,
  "net.eth0.rx": 125_000_000, "net.eth0.tx": 5_000_000, "net.eth0.errors": 0, "net.eth0.speed": 10e9,
  "gpu.0.util": 77, "gpu.0.temp": 66, "gpu.0.vram.used": 8 * 1024 ** 3, "gpu.0.vram.total": 24 * 1024 ** 3,
  "gpu.0.power": 210, "gpu.0.power.limit": 350, "gpu.0.fan": 55, "disk.sda.read": 80_000_000,
  "disk.sda.write": 1_000_000, "disk.sda.iops": 150, "disk.sda.util": 35, "disk.sda.temp": 36,
  "sys.load1": 1.5, "sys.load5": 2, "sys.load15": 2.5, "sys.uptime": 259200,
};
const HISTORY = {
  range: "5m",
  stepSeconds: 0,
  series: {
    "cpu.0.util": { t: [1, 2, 3], v: [10, 20, 30] },
    "mem.used": { t: [1, 2, 3], v: [10 * 1024 ** 3, 11 * 1024 ** 3, 12 * 1024 ** 3] },
    "net.eth0.rx": { t: [1, 2, 3], v: [1e8, 1.1e8, 1.25e8] },
    "net.eth0.tx": { t: [1, 2, 3], v: [4e6, 4.5e6, 5e6] },
    "gpu.0.util": { t: [1, 2, 3], v: [60, 70, 77] },
    "disk.sda.util": { t: [1, 2, 3], v: [20, 30, 35] },
    "sys.load1": { t: [1, 2, 3], v: [1, 1.2, 1.5] },
  },
};
const ENTRIES = [
  { name: "Documents", path: "Documents", dir: true, link: false, size: 4096, mode: "drwxr-xr-x", modifiedAt: "2026-01-15T10:00:00Z" },
  { name: "photos", path: "photos", dir: true, link: false, size: 4096, mode: "drwxr-xr-x", modifiedAt: "2026-01-14T09:30:00Z" },
  { name: "notes.txt", path: "notes.txt", dir: false, link: false, size: 1840, mode: "-rw-r--r--", modifiedAt: "2026-01-13T18:20:00Z" },
];
const ENTRY = { path: ".", root: ROOT, entries: ENTRIES, next: "" };
const ALERTS = { items: [], summary: { open: 0, acknowledged: 0, critical: 0, warning: 0 } };

const json = (body: unknown, status = 200) => ({
  status,
  contentType: "application/json",
  body: JSON.stringify(body),
});

async function prepare(page: Page, login = false) {
  // Silent socket: no live frame ever changes a value between two runs.
  await page.addInitScript(() => {
    class SilentWS extends EventTarget {
      static CONNECTING = 0;
      static OPEN = 1;
      static CLOSING = 2;
      static CLOSED = 3;
      readyState = 0;
      binaryType = "blob";
      bufferedAmount = 0;
      extensions = "";
      protocol = "";
      url: string;
      onopen: ((ev: Event) => unknown) | null = null;
      onmessage: ((ev: MessageEvent) => unknown) | null = null;
      onclose: ((ev: CloseEvent) => unknown) | null = null;
      onerror: ((ev: Event) => unknown) | null = null;
      constructor(url: string | URL) {
        super();
        this.url = String(url);
      }
      send() {}
      close() {
        this.readyState = 3;
      }
    }
    (window as unknown as { WebSocket: unknown }).WebSocket = SilentWS;
  });
  await page.route("**/api/v1/me/preferences", (r) => r.fulfill(json(PREFS)));
  await page.route("**/api/v1/metrics/catalog", (r) => r.fulfill(json(CATALOG)));
  await page.route("**/api/v1/metrics/snapshot", (r) => r.fulfill(json({ t: 1000, values: VALUES, stale: [] })));
  await page.route("**/api/v1/metrics/history**", (r) => r.fulfill(json(HISTORY)));
  await page.route("**/api/v1/alerts**", (r) => r.fulfill(json(ALERTS)));
  await page.route("**/api/v1/files/roots", (r) => r.fulfill(json({ roots: [ROOT] })));
  await page.route("**/api/v1/files/list**", (r) => r.fulfill(json(ENTRY)));
  await page.route("**/api/v1/jobs**", (r) => r.fulfill(json({ items: [] })));
  if (login) {
    await page.route("**/api/v1/auth/me", (r) =>
      r.fulfill(json({ type: "https://yubeos.dev/problems/unauthenticated", title: "Authentication required", status: 401, detail: "" }, 401)),
    );
  }
}

const SHOTS = [
  { name: "dashboard", path: "/" },
  { name: "files", path: "/files" },
  { name: "alerts", path: "/alerts" },
  { name: "appearance", path: "/settings/appearance" },
  { name: "login", path: "/", login: true },
] as const;

for (const shot of SHOTS) {
  test(`visual baseline: ${shot.name}`, async ({ page }) => {
    await prepare(page, "login" in shot && shot.login === true);
    await page.goto(shot.path);
    await expect(page.getByRole("heading").first()).toBeVisible();
    // Let the lazy chunk and its first queries finish before the capture.
    await page.waitForLoadState("networkidle");
    await expect(page).toHaveScreenshot(`${shot.name}.png`, { animations: "disabled", maxDiffPixelRatio: 0.01 });
  });
}

const PAGE_PATHS = ["/", "/alerts", "/files", "/disks", "/sharing", "/vms", "/addons", "/repo-papers", "/terminal", "/audit", "/settings/access", "/settings/security", "/settings/system", "/settings/appearance"];

test("no page has a horizontal scrollbar", async ({ page }) => {
  test.setTimeout(120_000);
  await prepare(page);
  const overflowing: string[] = [];
  for (const path of PAGE_PATHS) {
    await page.goto(path);
    await expect(page.getByRole("heading", { level: 1 }).first()).toBeVisible();
    await page.waitForLoadState("networkidle");
    const over = await page.evaluate(() => {
      const root = document.documentElement;
      return root.scrollWidth - root.clientWidth;
    });
    if (over > 1) overflowing.push(`${path} (${over}px)`);
  }
  expect(overflowing, `pages wider than the viewport: ${overflowing.join(", ")}`).toEqual([]);
});
