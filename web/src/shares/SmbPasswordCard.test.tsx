import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { StepUpProvider } from "../auth/StepUp";
import { jsonRes, problem, routeFetch } from "../test/fetchMock";
import { SmbPasswordCard } from "./SmbPasswordCard";

afterEach(() => vi.unstubAllGlobals());

function card() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}><StepUpProvider><SmbPasswordCard /></StepUpProvider></QueryClientProvider>);
}

const type = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } });

describe("SMB password card", () => {
  it("shows whether a password exists, validates locally and sends the password only on PUT", async () => {
    let set = false;
    const { calls } = routeFetch({
      "GET /shares/smb-user": () => jsonRes({ user: "alice", passwordSet: set }),
      "PUT /shares/smb-user": () => { set = true; return new Response(null, { status: 204 }); },
    });
    card();
    expect(await screen.findByText("alice: no SMB password yet")).toBeInTheDocument();

    type("New SMB password", "short");
    fireEvent.click(screen.getByRole("button", { name: "Set SMB password" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("at least 8");
    type("New SMB password", "long-enough-1");
    type("Repeat SMB password", "different-1");
    fireEvent.click(screen.getByRole("button", { name: "Set SMB password" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("do not match");
    expect(calls.some((c) => c.key === "PUT /shares/smb-user")).toBe(false); // nothing sent yet

    type("Repeat SMB password", "long-enough-1");
    fireEvent.click(screen.getByRole("button", { name: "Set SMB password" }));
    expect(await screen.findByText("SMB password saved.")).toBeInTheDocument();
    expect(await screen.findByText("alice: SMB password is set")).toBeInTheDocument();
    expect((screen.getByLabelText("New SMB password") as HTMLInputElement).value).toBe(""); // not kept in the page
    expect(screen.getByRole("button", { name: "Change SMB password" })).toBeInTheDocument();
  });

  it("asks for a second factor when the server demands one, then retries", async () => {
    let fresh = false;
    const { calls } = routeFetch({
      "GET /shares/smb-user": jsonRes({ user: "alice", passwordSet: false }),
      "PUT /shares/smb-user": () => (fresh ? new Response(null, { status: 204 }) : problem(403, "step-up-required")),
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
      "POST /auth/stepup": () => { fresh = true; return new Response(null, { status: 204 }); },
    });
    card();
    await screen.findByText("alice: no SMB password yet");
    type("New SMB password", "long-enough-1");
    type("Repeat SMB password", "long-enough-1");
    fireEvent.click(screen.getByRole("button", { name: "Set SMB password" }));
    await screen.findByRole("dialog");
    fireEvent.change(await screen.findByLabelText("Authenticator code"), { target: { value: "111222" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(calls.filter((c) => c.key === "PUT /shares/smb-user")).toHaveLength(2));
    expect(await screen.findByText("SMB password saved.")).toBeInTheDocument();
  });

  it("shows server errors and hides itself when the deployment cannot manage SMB accounts", async () => {
    routeFetch({
      "GET /shares/smb-user": jsonRes({ user: "alice", passwordSet: false }),
      "PUT /shares/smb-user": problem(422, "validation"),
    });
    const first = card();
    await screen.findByText("alice: no SMB password yet");
    type("New SMB password", "long-enough-1");
    type("Repeat SMB password", "long-enough-1");
    fireEvent.click(screen.getByRole("button", { name: "Set SMB password" }));
    expect(await screen.findByRole("alert")).toBeInTheDocument();
    first.unmount();

    routeFetch({ "GET /shares/smb-user": problem(503, "smb-accounts-unavailable") });
    card();
    await waitFor(() => expect(screen.queryByRole("heading", { name: "Your SMB password" })).not.toBeInTheDocument());
  });
});
