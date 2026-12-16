import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { getLang, setLang } from "../i18n";
import { SetupPage } from "./SetupPage";

describe("SetupPage", () => {
  const before = getLang();
  beforeEach(() => window.history.pushState({}, "", "/setup?token=abc"));
  afterEach(async () => { await setLang(before); });

  it("is translated and validates before calling the server", async () => {
    await setLang("it");
    render(<MemoryRouter><SetupPage /></MemoryRouter>);
    expect(screen.getByRole("heading", { name: "Imposta la password" })).toBeInTheDocument();
    expect(window.location.search).toBe(""); // the token leaves the address bar immediately

    await userEvent.type(screen.getByLabelText("Nuova password"), "una-frase-molto-lunga-1");
    await userEvent.type(screen.getByLabelText("Ripeti la password"), "una-frase-molto-lunga-2");
    await userEvent.click(screen.getByRole("button", { name: "Salva la password" }));
    expect(await screen.findByText("Le due password non coincidono.")).toBeInTheDocument();
  });

  it("explains a missing token in English too", async () => {
    window.history.pushState({}, "", "/setup");
    await setLang("en");
    render(<MemoryRouter><SetupPage /></MemoryRouter>);
    expect(screen.getByRole("alert")).toHaveTextContent("This page needs a setup link");
  });
});
