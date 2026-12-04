import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { INFO, jsonRes, problem, routeFetch } from "../test/fetchMock";
import { AddonsPage } from "./AddonsPage";

afterEach(() => vi.unstubAllGlobals());

const ADDON = { id: "a1", name: "Foo", state: "stopped", embed: "none" };

function page() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><AddonsPage /></QueryClientProvider>);
}

describe("Add-ons page", () => {
  it("asks for a second factor when the server demands a step-up, then retries the action", async () => {
    let fresh = false;
    const { calls } = routeFetch({
      "GET /system/info": jsonRes(INFO),
      "GET /addons": jsonRes({ items: [ADDON] }),
      "GET /addons/catalog": jsonRes({ items: [] }),
      "POST /addons/a1/action": () => (fresh ? jsonRes({}) : problem(403, "step-up-required")),
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
      "POST /auth/stepup": () => { fresh = true; return new Response(null, { status: 204 }); },
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Start" }));
    await screen.findByRole("dialog");
    fireEvent.change(await screen.findByLabelText("Authenticator code"), { target: { value: "111222" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(calls.filter((c) => c.key === "POST /addons/a1/action")).toHaveLength(2));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("shows no error when the person cancels the step-up", async () => {
    routeFetch({
      "GET /addons": jsonRes({ items: [ADDON] }),
      "GET /addons/catalog": jsonRes({ items: [] }),
      "POST /addons/a1/action": problem(403, "step-up-required"),
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
    });
    page();
    fireEvent.click(await screen.findByRole("button", { name: "Start" }));
    await screen.findByRole("dialog");
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
