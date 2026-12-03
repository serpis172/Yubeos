import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "../app/App";
import { INFO, jsonRes, ME, problem, routeFetch } from "../test/fetchMock";

vi.mock("qrcode", () => ({ default: { toDataURL: vi.fn(async () => "data:image/png;base64,AAAA") } }));

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); window.history.pushState({}, "", "/"); });

const DEVICE = { id: "d2", label: "Phone", kind: "trusted", current: false, lastUsedAt: "2026-01-01T00:00:00Z" };

function open() {
  window.history.pushState({}, "", "/settings/security");
  return routeFetch({
    "GET /auth/me": jsonRes(ME),
    "GET /system/info": jsonRes(INFO),
    "GET /auth/factors": jsonRes({ totp: true, passkeys: [], recoveryCodesLeft: 10, required: true }),
    "GET /auth/devices": jsonRes({ items: [DEVICE] }),
    "DELETE /auth/devices/d2": problem(500, "internal"),
    "POST /auth/devices:revokeAll": problem(500, "internal"),
  });
}

describe("Security page, devices", () => {
  it("shows an error when revoking one device fails", async () => {
    open();
    render(<App />);
    fireEvent.click(await screen.findByRole("button", { name: "Revoke" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
  });

  it("asks before signing out everywhere, and reports a failure instead of redirecting", async () => {
    const { calls } = open();
    const confirm = vi.spyOn(window, "confirm").mockReturnValueOnce(false).mockReturnValueOnce(true);
    render(<App />);
    const btn = await screen.findByRole("button", { name: /Sign out everywhere/ });
    fireEvent.click(btn);
    expect(calls.some((c) => c.key === "POST /auth/devices:revokeAll")).toBe(false);
    fireEvent.click(btn);
    await waitFor(() => expect(calls.some((c) => c.key === "POST /auth/devices:revokeAll")).toBe(true));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(confirm).toHaveBeenCalledTimes(2);
  });
});
