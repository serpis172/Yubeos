import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { FilesPage } from "./FilesPage";

const entry = (name: string) => ({ name, path: name, dir: false, link: false, size: 1, mode: "-rw-r--r--", modifiedAt: "2026-01-01T00:00:00Z" });

function mockFetch() {
  return vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
    const url = new URL(String(input), "http://x");
    const json = (body: unknown) => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
    if (url.pathname.endsWith("/files/roots")) return json({ roots: [{ id: "r1", label: "data", path: "/data", readOnly: false }] });
    if (url.pathname.endsWith("/files/list")) {
      return url.searchParams.get("after") === "b"
        ? json({ root: { id: "r1", label: "data", path: "/data", readOnly: false }, path: ".", entries: [entry("c")] })
        : json({ root: { id: "r1", label: "data", path: "/data", readOnly: false }, path: ".", entries: [entry("a"), entry("b")], next: "b" });
    }
    return new Response("{}", { status: 404 });
  });
}

function renderPage() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><FilesPage /></QueryClientProvider>);
}

describe("FilesPage", () => {
  afterEach(() => vi.restoreAllMocks());

  it("offers labelled row actions in a keyboard menu", async () => {
    mockFetch();
    renderPage();
    await screen.findByText("a");
    const trigger = screen.getByRole("button", { name: "Actions: a" });
    trigger.focus();
    await userEvent.keyboard("{Enter}");
    const menu = await screen.findByRole("menu", { name: "Actions: a" });
    expect(menu).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Open" })).toHaveFocus();
    await userEvent.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitem", { name: "Download" })).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).not.toBeInTheDocument();
    expect(trigger).toHaveFocus();
  });

  it("loads the next page of a large folder on demand", async () => {
    const fetchSpy = mockFetch();
    renderPage();
    expect(await screen.findByText("a")).toBeInTheDocument();
    expect(screen.queryByText("c")).not.toBeInTheDocument();
    await userEvent.click(await screen.findByRole("button", { name: "Load more" }));
    expect(await screen.findByText("c")).toBeInTheDocument();
    await waitFor(() => expect(screen.queryByRole("button", { name: "Load more" })).not.toBeInTheDocument());
    expect(fetchSpy.mock.calls.some(([u]) => String(u).includes("after=b"))).toBe(true);
  });
});
