import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { App } from "../app/App";
import { INFO, jsonRes, ME, problem, routeFetch } from "../test/fetchMock";

afterEach(() => { vi.unstubAllGlobals(); window.history.pushState({}, "", "/"); });

const ADMIN = { ...ME, role: "admin" as const };
const SMTP = {
  configured: true, host: "smtp.example.com", port: 587, from: "nas@example.com",
  to: ["ops@example.com"], security: "starttls" as const, minSeverity: "warning" as const,
};
const RULES = {
  items: [
    { rule: "pool.capacity", enabled: true, warnThreshold: 0, critThreshold: 0, defaultWarn: 90, defaultCrit: 95 },
    { rule: "disk.smart", enabled: true, warnThreshold: 0, critThreshold: 0 },
  ],
};

/** Routes every card SystemPage renders for an administrator; tests override the SMTP calls they exercise. */
function systemRoutes(extra: Record<string, Response | ((init?: RequestInit) => Response)> = {}) {
  return routeFetch({
    "GET /auth/me": jsonRes(ADMIN),
    "GET /system/info": jsonRes(INFO),
    "GET /settings/notifications": jsonRes({ configured: false, minSeverity: "warning" }),
    "GET /settings/smtp": jsonRes(SMTP),
    "GET /settings/alerts/rules": jsonRes(RULES),
    ...extra,
  });
}

function openSystemPage() {
  window.history.pushState({}, "", "/settings/system");
  render(<App />);
}

/** The Save/Disable buttons exist on the webhook card too: always scope an assertion to the mail card. */
const mailCard = () => within(screen.getByRole("region", { name: "Alert email" }));

describe("System page — alert email", () => {
  it("never renders the stored password and saves the typed one with the parsed recipients", async () => {
    let saved: Record<string, unknown> | undefined;
    systemRoutes({
      "PUT /settings/smtp": (init) => {
        saved = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
        return jsonRes(SMTP);
      },
    });
    openSystemPage();

    expect(await screen.findByText("Emailing ops@example.com through smtp.example.com")).toBeInTheDocument();
    const host = screen.getByLabelText("SMTP host") as HTMLInputElement;
    const password = screen.getByLabelText("Password") as HTMLInputElement;
    expect(host.value).toBe("smtp.example.com");
    // The API never returns the password: the field starts empty even for a configured channel.
    expect(password.value).toBe("");
    expect(password.type).toBe("password");
    expect(screen.getByPlaceholderText("Leave empty to keep the stored password")).toBeInTheDocument();

    fireEvent.change(screen.getByLabelText("Recipients (comma-separated)"), { target: { value: "a@example.com, b@example.com" } });
    fireEvent.change(password, { target: { value: "s3cret" } });
    fireEvent.click(mailCard().getByRole("button", { name: "Save" }));

    await waitFor(() => expect(saved).toBeDefined());
    expect(saved).toMatchObject({
      host: "smtp.example.com", port: 587, to: ["a@example.com", "b@example.com"], password: "s3cret", security: "starttls",
    });
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
    // After a successful save the secret is cleared from the form, never kept in the page.
    await waitFor(() => expect((screen.getByLabelText("Password") as HTMLInputElement).value).toBe(""));
  });

  it("asks for a second factor when the server requires step-up and then retries the save", async () => {
    let fresh = false;
    const { calls } = systemRoutes({
      "PUT /settings/smtp": () => (fresh ? jsonRes(SMTP) : problem(403, "step-up-required")),
      "POST /auth/stepup/begin": jsonRes({ challengeId: "s1", methods: ["totp"], webauthn: {} }),
      "POST /auth/stepup": () => { fresh = true; return new Response(null, { status: 204 }); },
    });
    openSystemPage();
    await screen.findByText("Emailing ops@example.com through smtp.example.com");

    fireEvent.click(mailCard().getByRole("button", { name: "Save" }));
    await screen.findByRole("dialog");
    fireEvent.change(await screen.findByLabelText("Authenticator code"), { target: { value: "111222" } });
    fireEvent.click(screen.getByRole("button", { name: "Confirm" }));

    await waitFor(() => expect(calls.filter((c) => c.key === "PUT /settings/smtp")).toHaveLength(2));
    expect(calls.some((c) => c.key === "POST /auth/stepup")).toBe(true);
    expect(await screen.findByText("Saved.")).toBeInTheDocument();
  });

  it("keeps Save disabled until a host is typed when no channel is configured", async () => {
    systemRoutes({ "GET /settings/smtp": jsonRes({ configured: false, minSeverity: "warning" }) });
    openSystemPage();

    expect(await screen.findByText("No mail channel configured.")).toBeInTheDocument();
    expect(mailCard().getByRole("button", { name: "Save" })).toBeDisabled();
    fireEvent.change(screen.getByLabelText("SMTP host"), { target: { value: "relay.lan" } });
    await waitFor(() => expect(mailCard().getByRole("button", { name: "Save" })).toBeEnabled());
    // Nothing to disable while no channel is stored.
    expect(mailCard().queryByRole("button", { name: "Disable" })).not.toBeInTheDocument();
  });
});

describe("System page — alert rules (A-09)", () => {
  it("saves a threshold override and a 24-hour rule silence", async () => {
    const saves: { url: string; body: Record<string, unknown> }[] = [];
    systemRoutes({
      "PUT /settings/alerts/rules/pool.capacity": (init) => {
        saves.push({ url: "pool.capacity", body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown> });
        return jsonRes(RULES.items[0]);
      },
      "PUT /settings/alerts/rules/disk.smart": (init) => {
        saves.push({ url: "disk.smart", body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown> });
        return jsonRes(RULES.items[1]);
      },
    });
    openSystemPage();
    const card = await screen.findByRole("region", { name: "Alert rules" });
    const pool = await within(card).findByRole("listitem", { name: "Pool capacity" });
    expect(within(pool).getByLabelText("Enabled")).toBeChecked();

    fireEvent.change(within(pool).getByLabelText("Warning threshold — Pool capacity"), { target: { value: "70" } });
    fireEvent.change(within(pool).getByLabelText("Critical threshold — Pool capacity"), { target: { value: "85" } });
    fireEvent.click(within(pool).getByRole("button", { name: "Save rule" }));
    await waitFor(() => expect(saves).toHaveLength(1));
    expect(saves[0]).toMatchObject({ url: "pool.capacity", body: { enabled: true, warnThreshold: 70, critThreshold: 85, silencedUntil: 0 } });
    expect(await within(pool).findByText("Saved.")).toBeInTheDocument();

    const smart = within(card).getByRole("listitem", { name: "Disk SMART" });
    expect(within(smart).queryByLabelText("Warning threshold — Disk SMART")).not.toBeInTheDocument();
    fireEvent.click(within(smart).getByRole("button", { name: "Silence 24 h" }));
    await waitFor(() => expect(saves).toHaveLength(2));
    expect(saves[1]!.url).toBe("disk.smart");
    expect(Number(saves[1]!.body.silencedUntil)).toBeGreaterThan(Date.now() + 23 * 3600 * 1000);
  });
});
