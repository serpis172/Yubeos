import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ME, jsonRes, routeFetch } from "../test/fetchMock";
import { AlertsPage } from "./AlertsPage";

const ALERT = {
  id: 7, rule: "pool.health", subject: "tank", severity: "critical", title: "Pool degraded",
  detail: "one disk is faulted", state: "open", openedAt: 1_700_000_000_000, updatedAt: 1_700_000_600_000,
};
const RESOLVED = {
  id: 6, rule: "disk.temperature", subject: "sda", severity: "warning", title: "Disk hot",
  state: "resolved", openedAt: 1_699_999_000_000, updatedAt: 1_699_999_000_000 + 3 * 3_600_000,
  acknowledgedAt: 1_699_999_000_000, acknowledgedBy: "bob",
};
const SUMMARY = { open: 1, acknowledged: 0, critical: 1, warning: 0 };

function page() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><AlertsPage /></QueryClientProvider>);
}

describe("AlertsPage", () => {
  afterEach(() => { vi.unstubAllGlobals(); cleanup(); });

  it("shows the open alerts and filters them by severity", async () => {
    routeFetch({
      "GET /auth/me": jsonRes({ ...ME, role: "admin" }),
      "GET /alerts?state=open": jsonRes({ items: [ALERT], summary: SUMMARY }),
      "GET /alerts?state=all": jsonRes({ items: [ALERT, RESOLVED], summary: SUMMARY }),
    });
    page();
    expect(await screen.findByText("Pool degraded")).toBeInTheDocument();
    expect(screen.queryByText("Disk hot")).not.toBeInTheDocument();

    // "All states" asks the API for the resolved rows too, and the severity filter narrows what is shown.
    await userEvent.selectOptions(screen.getByLabelText("State"), "all");
    expect(await screen.findByText("Disk hot")).toBeInTheDocument();
    await userEvent.selectOptions(screen.getByLabelText("Severity"), "critical");
    await waitFor(() => expect(screen.queryByText("Disk hot")).not.toBeInTheDocument());
    expect(screen.getByText("Pool degraded")).toBeInTheDocument();
    // A resolved alert reports how long it lasted.
    await userEvent.selectOptions(screen.getByLabelText("Severity"), "warning");
    expect(await screen.findByText("3 h")).toBeInTheDocument();
  });

  it("acknowledges an alert as an administrator and hides the action for a user", async () => {
    const { calls } = routeFetch({
      "GET /auth/me": jsonRes({ ...ME, role: "admin" }),
      "GET /alerts?state=open": jsonRes({ items: [ALERT], summary: SUMMARY }),
      "POST /alerts/7/ack": jsonRes({ ...ALERT, state: "acknowledged", acknowledgedBy: "bob" }),
    });
    page();
    const ack = await screen.findByRole("button", { name: "Acknowledge" });
    await userEvent.click(ack);
    await waitFor(() => expect(calls.some((c) => c.key === "POST /alerts/7/ack")).toBe(true));

    // A second page, without the administrator's actions.
    cleanup();
    vi.unstubAllGlobals();
    routeFetch({
      "GET /auth/me": jsonRes(ME),
      "GET /alerts?state=open": jsonRes({ items: [ALERT], summary: SUMMARY }),
    });
    page();
    expect(await screen.findByText("Pool degraded")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Acknowledge" })).not.toBeInTheDocument();
  });
});
