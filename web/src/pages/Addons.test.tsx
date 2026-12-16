import { act, render, screen } from "@testing-library/react";
import { App } from "../app/App";
import { INFO, jsonRes, ME, routeFetch } from "../test/fetchMock";

afterEach(() => { vi.unstubAllGlobals(); window.history.pushState({}, "", "/"); });

const ITEMS = [
  { id: "jellyfin", name: "Jellyfin", version: "10.10.3-1", state: "running", embed: "link", sidebar: true, url: "http://192.168.1.10:20001/" },
  { id: "kuma", name: "Uptime Kuma", state: "stopped", embed: "link", sidebar: true, urlBlocked: "same-host" },
];

describe("Add-ons page", () => {
  it("lists add-ons and opens them in a new tab without opener access", async () => {
    window.history.pushState({}, "", "/addons");
    routeFetch({ "GET /auth/me": jsonRes(ME), "GET /system/info": jsonRes(INFO), "GET /addons": jsonRes({ items: ITEMS }) });
    render(<App />);
    const link = await screen.findByRole("link", { name: "Open" });
    expect(link).toHaveAttribute("href", "http://192.168.1.10:20001/");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link.getAttribute("rel")).toContain("noopener");
    expect(await screen.findByText("No safe link")).toBeInTheDocument(); // blocked one has no link
    expect(screen.getAllByRole("link", { name: /Jellyfin/ }).length).toBeGreaterThan(0); // sidebar entry too
  });

  it("shows an empty state and a warning when the runtime is down", async () => {
    window.history.pushState({}, "", "/addons");
    routeFetch({ "GET /auth/me": jsonRes(ME), "GET /system/info": jsonRes(INFO), "GET /addons": jsonRes({ items: [], unavailable: true }) });
    render(<App />);
    expect(await screen.findByText("No add-ons installed yet.")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("not reachable");
  });

  it("pages the app store and loads a card icon only when it scrolls into view (A-E04)", async () => {
    const callbacks: IntersectionObserverCallback[] = [];
    class FakeIO {
      root = null;
      rootMargin = "";
      thresholds = [];
      constructor(cb: IntersectionObserverCallback) { callbacks.push(cb); }
      observe() { /* nothing to observe in jsdom */ }
      disconnect() { /* nothing to disconnect */ }
      unobserve() { /* nothing to unobserve */ }
      takeRecords() { return []; }
    }
    vi.stubGlobal("IntersectionObserver", FakeIO);
    const apps = Array.from({ length: 30 }, (_, i) => ({
      id: `app-${i}`, name: `App ${i}`, icon: `/api/v1/addons/store/icon/app-${i}`,
      tagline: { en: "tagline" }, installed: false,
    }));
    window.history.pushState({}, "", "/addons");
    routeFetch({
      "GET /auth/me": jsonRes(ME), "GET /system/info": jsonRes(INFO),
      "GET /addons": jsonRes({ items: [] }), "GET /addons/store": jsonRes({ items: apps }),
    });
    const { container } = render(<App />);
    expect(await screen.findByRole("button", { name: /App 0/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /App 24/ })).not.toBeInTheDocument();
    expect(screen.getByText("Page 1 of 2")).toBeInTheDocument();
    const icons = () => container.querySelectorAll('img[src*="/addons/store/icon/"]');
    expect(icons().length).toBe(0);

    act(() => {
      callbacks.at(-1)?.([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver);
    });
    expect(icons().length).toBe(1);

    await act(async () => { screen.getByRole("button", { name: "Next" }).click(); });
    expect(await screen.findByRole("button", { name: /App 24/ })).toBeInTheDocument();
    expect(screen.getByText("Page 2 of 2")).toBeInTheDocument();
  });
});
