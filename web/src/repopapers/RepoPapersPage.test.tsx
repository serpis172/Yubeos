import { fireEvent, render, screen, waitFor } from "@testing-library/react";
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

describe("Repo-Papers page", () => {
  it("labels the refresh button and reports a refresh that the server says failed", async () => {
    routeFetch({
      "GET /repopapers/topics": jsonRes({ items: [] }),
      "GET /repopapers/repos?window=7d&topic=&sort=trending": jsonRes(REPOS),
      "GET /repopapers/library?sort=recent": jsonRes({ items: [] }),
      "POST /repopapers/refresh": jsonRes({ ok: false, error: "GitHub rate limit" }),
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: /^Refresh/ }));
    expect(await screen.findByText(/GitHub rate limit/)).toBeInTheDocument();
    expect(screen.getByRole("group", { name: "Window" })).toBeInTheDocument();
  });

  it("saves a repository from the list into the personal library", async () => {
    let body: Record<string, unknown> | undefined;
    routeFetch({
      "GET /repopapers/topics": jsonRes({ items: [] }),
      "GET /repopapers/repos?window=7d&topic=&sort=trending": jsonRes({ ...REPOS, items: [{ id: "r1", name: "a/b", url: "https://x", stars: 1, score: 1 }] }),
      "GET /repopapers/library?sort=recent": jsonRes({ items: [] }),
      "POST /repopapers/library": (init) => {
        body = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return jsonRes({ id: 1, title: "a/b", url: "https://x", kind: "repo", tags: [], note: "", updatedAt: "2026-01-01T00:00:00Z" }, 201);
      },
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Save to library" }));
    await waitFor(() => expect(body).toBeDefined());
    expect(body).toMatchObject({ title: "a/b", url: "https://x", kind: "repo" });
    expect(await screen.findByRole("button", { name: "In library ✓" })).toBeDisabled();
  });

  it("does not leave a failed save as an unhandled rejection", async () => {
    routeFetch({
      "GET /repopapers/topics": jsonRes({ items: [] }),
      "GET /repopapers/repos?window=7d&topic=&sort=trending": jsonRes({ ...REPOS, items: [{ id: "r1", name: "a/b", url: "https://x", stars: 1, score: 1 }] }),
      "GET /repopapers/library?sort=recent": jsonRes({ items: [] }),
      "PUT /repopapers/state": problem(500, "internal"),
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Save" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });
});
