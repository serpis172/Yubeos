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

  it("will not create an NFS share without clients, and sends the clients it was given", async () => {
    const calls: { key: string; body?: string }[] = [];
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
      const url = new URL(String(input), "http://x");
      const method = (init?.method ?? "GET").toUpperCase();
      calls.push({ key: `${method} ${url.pathname}`, body: typeof init?.body === "string" ? init.body : undefined });
      const json = (b: unknown, status = 200) => new Response(JSON.stringify(b), { status, headers: { "Content-Type": "application/json" } });
      if (url.pathname.endsWith("/files/roots")) return json({ roots: [{ id: "r1", label: "tank", path: "/mnt/tank" }] });
      if (url.pathname.endsWith("/shares") && method === "GET") return json({ items: [], drift: [] });
      if (url.pathname.endsWith("/shares") && method === "POST") return json({ ...share, protocol: "nfs" }, 201);
      return json({}, 404);
    });
    renderPage();
    await userEvent.type(await screen.findByLabelText("Name"), "media");
    await userEvent.selectOptions(screen.getByLabelText("Protocol"), "nfs");
    const create = screen.getByRole("button", { name: "Create share" });
    await waitFor(() => expect(screen.getByLabelText(/Allowed clients/)).toBeInTheDocument());
    expect(create).toBeDisabled(); // NFS without clients
    await userEvent.type(screen.getByLabelText(/Allowed clients/), "192.168.1.0/24, 10.0.0.5");
    expect(create).toBeEnabled();
    await userEvent.click(create);
    await waitFor(() => expect(calls.some((c) => c.key === "POST /api/v1/shares" || c.key.endsWith("POST /shares"))).toBe(true));
    const post = calls.find((c) => c.key.startsWith("POST") && c.key.endsWith("/shares"))!;
    expect(JSON.parse(post.body!)).toMatchObject({ protocol: "nfs", hostsAllow: ["192.168.1.0/24", "10.0.0.5"] });
  });

  it("flags an existing NFS share that has no clients", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = new URL(String(input), "http://x");
      const json = (b: unknown) => new Response(JSON.stringify(b), { status: 200, headers: { "Content-Type": "application/json" } });
      if (url.pathname.endsWith("/files/roots")) return json({ roots: [] });
      return json({ items: [{ ...share, protocol: "nfs", hostsAllow: [] }], drift: [] });
    });
    renderPage();
    expect(await screen.findByText("Not exported: no clients listed.")).toBeInTheDocument();
  });
});
