import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { addonAction } from "../lib/client";
import { jsonRes, problem, routeFetch } from "../test/fetchMock";
import { StepUpProvider, useStepUp } from "./StepUp";

afterEach(() => vi.unstubAllGlobals());

function TwoCalls({ onDone }: { onDone: (n: number) => void }) {
  const run = useStepUp();
  return (
    <button onClick={() => {
      let n = 0;
      const act = () => addonAction("x", "start");
      void Promise.all([run(act), run(act)]).then(() => onDone(++n));
    }}>go</button>
  );
}

describe("StepUpProvider", () => {
  it("serves two simultaneous sensitive calls with one dialog and resolves both", async () => {
    let fresh = false;
    const { calls } = routeFetch({
      "POST /addons/x/action": () => (fresh ? jsonRes({}) : problem(403, "step-up-required")),
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
      "POST /auth/stepup": () => { fresh = true; return new Response(null, { status: 204 }); },
    });
    const done = vi.fn();
    render(<StepUpProvider><TwoCalls onDone={done} /></StepUpProvider>);
    fireEvent.click(screen.getByRole("button", { name: "go" }));
    await screen.findByRole("dialog");
    expect(screen.getAllByRole("dialog")).toHaveLength(1);
    fireEvent.change(await screen.findByLabelText("Authenticator code"), { target: { value: "123456" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));
    await waitFor(() => expect(done).toHaveBeenCalledTimes(1));
    expect(calls.filter((c) => c.key === "POST /auth/stepup/begin")).toHaveLength(1);
    expect(calls.filter((c) => c.key === "POST /addons/x/action")).toHaveLength(4); // 2 refused + 2 retried
  });
});
