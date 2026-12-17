import { defineConfig } from "@playwright/test";

/**
 * End-to-end smoke of the demo daemon (docs/TESTING.md §5). It needs a running `yubeosd --demo` with the built UI:
 *
 *   cd web && npm run build && cd .. && go run ./cmd/yubeosd --demo --no-tls --listen 127.0.0.1:8443
 *   cd web && npm run test:e2e
 *
 * The demo has no authentication and mock hardware, which is why this suite can drive every screen without a lab.
 * It is a smoke test: each case proves a screen opens and its main action reaches the API, not the depth a unit test
 * covers.
 *
 * Two viewports (A-M17): `desktop` is 1280x720 and runs every spec; `mobile` is 390x844 and runs the accessibility
 * scan, the keyboard walk and the visual baselines, so the layout is checked at phone width on every run.
 */
export default defineConfig({
  testDir: "./e2e",
  timeout: 30_000,
  expect: { timeout: 8_000 },
  fullyParallel: false,
  workers: 1, // one demo database: parallel writers would race on the same folder
  retries: 0,
  reporter: [["list"]],
  use: {
    baseURL: process.env.YUBEOS_URL ?? "http://127.0.0.1:8443",
    locale: "en-US", // the UI follows the browser language; the selectors below are the English strings
    trace: "retain-on-failure",
    screenshot: "only-on-failure",
  },
  projects: [
    { name: "desktop", use: { viewport: { width: 1280, height: 720 } } },
    {
      name: "mobile",
      testMatch: /(a11y|keyboard|visual)\.spec\.ts/,
      use: { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true },
    },
  ],
});
