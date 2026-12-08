import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { jsonRes, problem, routeFetch } from "../test/fetchMock";
import { RepoPapersPage } from "./RepoPapersPage";

afterEach(() => vi.unstubAllGlobals());

const REPOS = { items: [], updatedAt: "2026-01-01T00:00:00Z", state: {} };

function page() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><RepoPapersPage /></QueryClientProvider>);
}

function listRoutes(sources: Response | (() => Response)) {
  return routeFetch({
    "GET /repopapers/topics": jsonRes({ items: [] }),
    "GET /repopapers/repos?window=7d&topic=&sort=trending": jsonRes(REPOS),
    "GET /repopapers/library?sort=recent": jsonRes({ items: [] }),
    "GET /repopapers/sources": sources,
  });
}

describe("Repo-Papers sources panel", () => {
  it("is not fetched until opened, then shows freshness and the last error per source", async () => {
    const { calls } = listRoutes(jsonRes({
      items: [
        { name: "github", enabled: true, lastFetch: "2026-01-01T00:00:00Z" },
        { name: "arxiv", enabled: true, lastError: "arXiv timeout" },
        { name: "huggingface", enabled: false },
      ],
    }));
    page();
    await screen.findByRole("heading", { name: "Repo-Papers" });
    // The panel is administrator-only server-side, so a plain load must not trigger a 403.
    expect(calls.some((c) => c.key === "GET /repopapers/sources")).toBe(false);

    fireEvent.click(screen.getByRole("button", { name: "Sources" }));

    expect(await screen.findByText("github")).toBeInTheDocument();
    expect(screen.getByText("arXiv timeout")).toBeInTheDocument();
    // Two sources are healthy (github fetched, huggingface never fetched): each shows the ok pill.
    expect(screen.getAllByText("ok")).toHaveLength(2);
    expect(screen.getByText("error")).toBeInTheDocument();
    expect(screen.getByText("Not fetched yet in this run.")).toBeInTheDocument();
    expect(calls.some((c) => c.key === "GET /repopapers/sources")).toBe(true);
  });

  it("explains a forbidden response instead of showing an empty panel", async () => {
    listRoutes(() => problem(403, "forbidden"));
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Sources" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Source details are visible to administrators only.");
  });

  it("can be closed again without dropping the ranked list", async () => {
    listRoutes(jsonRes({ items: [{ name: "github", enabled: true }] }));
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Sources" }));
    expect(await screen.findByText("github")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Sources" }));
    expect(screen.queryByText("github")).not.toBeInTheDocument();
    expect(screen.getByRole("tab", { name: "Repositories" })).toBeInTheDocument();
  });
});
