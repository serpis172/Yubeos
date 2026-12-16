import en from "./en";
import itDict from "./it";
import { getLang, initI18n, setLang, t } from "./index";

describe("i18n", () => {
  it("Italian has exactly the English keys and no empty strings", () => {
    expect(Object.keys(itDict).sort()).toEqual(Object.keys(en).sort());
    for (const [k, v] of Object.entries(itDict)) expect(v, k).not.toBe("");
  });

  it("keeps placeholders in translations", () => {
    for (const k of Object.keys(en) as (keyof typeof en)[]) {
      const ph = (s: string) => (s.match(/\{\w+\}/g) ?? []).sort().join();
      expect(ph(itDict[k]), k).toBe(ph(en[k]));
    }
  });

  it("loads the active dictionary and switches on demand", async () => {
    const before = getLang();
    await initI18n();
    expect(getLang()).toBe(before);
    expect(document.documentElement.lang).toBe(before);

    await setLang("it");
    expect(getLang()).toBe("it");
    expect(document.documentElement.lang).toBe("it");
    expect(t("nav.security")).toBe("Sicurezza");

    await setLang("en");
    expect(getLang()).toBe("en");
    expect(t("nav.security")).toBe("Security");
    await setLang(before);
  });

  it("keeps the last language when switches overlap", async () => {
    const before = getLang();
    await setLang("en");
    const first = setLang("it");
    const second = setLang("en");
    await Promise.all([first, second]);
    expect(getLang()).toBe("en");
    expect(t("nav.security")).toBe("Security");
    await setLang(before);
  });

  it("uses the plural form for a count", async () => {
    const before = getLang();
    await setLang("en");
    expect(t("files.lines", { count: 1 })).toBe("1 line");
    expect(t("files.lines", { count: 3 })).toBe("3 lines");
    await setLang("it");
    expect(t("files.lines", { count: 1 })).toBe("1 riga");
    expect(t("files.lines", { count: 3 })).toBe("3 righe");
    await setLang(before);
  });

  it("switches language and interpolates", async () => {
    const before = getLang();
    await setLang("it");
    expect(t("nav.security")).toBe("Sicurezza");
    expect(t("shell.serverError", { status: 500 })).toContain("500");
    await setLang("en");
    expect(t("nav.security")).toBe("Security");
    await setLang(before);
  });
});
