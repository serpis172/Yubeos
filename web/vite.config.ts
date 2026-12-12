import { defineConfig } from "vitest/config";
import react from "@vitejs/plugin-react";

// Dev: `make demo` runs yubeosd --demo --no-tls on :8443; Vite proxies API + WebSockets to it.
const backend = process.env.YUBEOS_BACKEND ?? "http://127.0.0.1:8443";

export default defineConfig({
  plugins: [react()],
  server: {
    port: 5173,
    proxy: {
      "/api": { target: backend, changeOrigin: false },
      "/ws": { target: backend, ws: true },
      "/healthz": { target: backend },
    },
  },
  build: { outDir: "dist", emptyOutDir: true, sourcemap: false, target: "es2022", assetsInlineLimit: 0 }, // 0: never inline fonts as data: URIs (CSP font-src 'self')
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["./src/test/setup.ts"],
    // One jsdom instance per worker instead of one per test file: building the environment was half of the suite's
    // wall time (A-E13, A-I15). Every file still runs in its own VM context, so module state cannot leak between them.
    pool: "vmThreads",
    // e2e/ is Playwright's: it needs a running daemon, not jsdom.
    exclude: ["node_modules/**", "dist/**", "e2e/**"],
  },
});
