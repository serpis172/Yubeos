import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SharingPage } from "./SharingPage";

const share = { id: "shr_media", name: "media", path: "/mnt/tank/media", protocol: "smb", readOnly: true, browseable: true, guestOk: false,
  timeMachine: false, recycleBin: true, validUsers: [], validGroups: [], hostsAllow: [], enabled: true };

function mockFetch(calls: string[]) {
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
    const url = new URL(String(input), "http://x");
    const method = (init?.method ?? "GET").toUpperCase();
    calls.push(`${method} ${url.pathname}`);
    const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });
    if (url.pathname.endsWith("/files/roots")) return json({ roots: [{ id: "r1", label: "tank", path: "/mnt/tank" }] });
    if (url.pathname.endsWith("/shares") && method === "GET") return json({ items: [share], drift: [] });
    if (url.pathname.endsWith("/shares/apply")) return json({ items: [share], drift: [] });
    if (method === "DELETE") return new Response(null, { status: 204 });
    return json({}, 404);
  });
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><SharingPage /></QueryClientProvider>);
}

describe("SharingPage", () => {
  afterEach(() => vi.restoreAllMocks());

  it("asks before deleting a share and only then calls the API", async () => {
    const calls: string[] = [];
    mockFetch(calls);
    const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValueOnce(true);
    renderPage();
    const del = await screen.findByRole("button", { name: "Delete: media" });
    await userEvent.click(del);
    expect(calls.some((c) => c.startsWith("DELETE"))).toBe(false);
    await userEvent.click(del);
    await waitFor(() => expect(calls.some((c) => c.startsWith("DELETE") && c.endsWith("/shr_media"))).toBe(true));
    expect(confirm).toHaveBeenCalledTimes(2);
  });

  it("confirms a successful apply", async () => {
    mockFetch([]);
    renderPage();
    await userEvent.click(await screen.findByRole("button", { name: "Apply configuration" }));
    expect(await screen.findByText("Configuration applied.")).toBeInTheDocument();
  });
});
