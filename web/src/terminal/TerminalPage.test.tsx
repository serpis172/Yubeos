import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { jsonRes, problem, routeFetch } from "../test/fetchMock";
import { TerminalPage } from "./TerminalPage";

// xterm needs a real canvas/layout engine; the page logic is what is under test here.
vi.mock("./TerminalView", () => ({ TerminalView: ({ id }: { id: string }) => <div data-testid="view">{id}</div> }));

afterEach(() => { vi.unstubAllGlobals(); localStorage.clear(); });

const SESSION = { id: "t1", createdAt: "2026-01-01T00:00:00Z", lastActivity: "2026-01-01T00:00:00Z", cols: 120, rows: 32, pid: 1, attached: false };

function page() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><TerminalPage /></QueryClientProvider>);
}

describe("Terminal page", () => {
  it("asks for a second factor when a remote session opens a terminal, then retries", async () => {
    let fresh = false;
    let created = false;
    const { calls } = routeFetch({
      "GET /terminal/sessions": () => jsonRes({ items: created ? [SESSION] : [] }),
      "POST /terminal/sessions": () => { if (!fresh) return problem(403, "step-up-required"); created = true; return jsonRes(SESSION, 201); },
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
      "POST /auth/stepup": () => { fresh = true; return new Response(null, { status: 204 }); },
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "New terminal" }));
    await screen.findByRole("dialog");
    fireEvent.change(await screen.findByLabelText("Authenticator code"), { target: { value: "111222" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    expect(await screen.findByTestId("view")).toHaveTextContent("t1");
    expect(calls.filter((c) => c.key === "POST /terminal/sessions")).toHaveLength(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("saves a tab name on Enter and drops it on Escape", async () => {
    routeFetch({ "GET /terminal/sessions": jsonRes({ items: [SESSION] }) });
    page();
    const tab = await screen.findByRole("button", { name: "Terminal 1" });
    fireEvent.doubleClick(tab);
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "build box" } });
    fireEvent.submit(input.closest("form")!);
    expect(await screen.findByRole("button", { name: "build box" })).toBeInTheDocument();

    fireEvent.doubleClick(screen.getByRole("button", { name: "build box" }));
    const again = await screen.findByRole("textbox");
    fireEvent.change(again, { target: { value: "oops" } });
    fireEvent.keyDown(again, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("textbox")).not.toBeInTheDocument());
    expect(screen.getByRole("button", { name: "build box" })).toBeInTheDocument();
  });

  it("restores a tab name after a reload (A-11)", async () => {
    routeFetch({ "GET /terminal/sessions": jsonRes({ items: [SESSION] }) });
    const first = page();
    const tab = await screen.findByRole("button", { name: "Terminal 1" });
    fireEvent.doubleClick(tab);
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "logs" } });
    fireEvent.submit(input.closest("form")!);
    expect(await screen.findByRole("button", { name: "logs" })).toBeInTheDocument();
    first.unmount();

    // A fresh page with the same session list renders the stored name instead of "Terminal 1".
    page();
    expect(await screen.findByRole("button", { name: "logs" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Terminal 1" })).not.toBeInTheDocument();
  });
});
