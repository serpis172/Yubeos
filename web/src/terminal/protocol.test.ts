import { describe, expect, it } from "vitest";
import { PING_INTERVAL_MS, terminalSocketUrl } from "./protocol";

describe("terminal protocol helpers", () => {
  it("uses wss on https and ws on http, on the serving origin", () => {
    expect(terminalSocketUrl("abc", { protocol: "https:", host: "nas.local:8443" })).toBe("wss://nas.local:8443/ws/terminal/abc");
    expect(terminalSocketUrl("abc", { protocol: "http:", host: "localhost:8443" })).toBe("ws://localhost:8443/ws/terminal/abc");
  });

  it("escapes the session id", () => {
    expect(terminalSocketUrl("a/b", { protocol: "https:", host: "h" })).toBe("wss://h/ws/terminal/a%2Fb");
  });

  it("pings well inside the server's 60 s idle close", () => {
    expect(PING_INTERVAL_MS).toBeLessThan(60_000);
    expect(PING_INTERVAL_MS).toBeGreaterThan(0);
  });
});
