import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource-variable/inter";
import "@fontsource-variable/jetbrains-mono";
import "@fontsource-variable/space-grotesk";
import { App } from "./app/App";
import { initI18n } from "./i18n";
import "./theme/tokens.css";
import "./theme/base.css";

// The active dictionary is a separate chunk (A-E08): wait for it before the first render so every `t()` is
// synchronous and no English flash reaches an Italian user. A failed non-English chunk falls back to English inside
// initI18n() (A-I21); only a missing English chunk reaches the catch below.
void initI18n().then(() => {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}).catch((err) => {
  console.error("i18n: could not load the active dictionary", err);
  const root = document.getElementById("root");
  if (!root) return;
  root.textContent = "";
  const box = document.createElement("div");
  box.setAttribute("role", "alert");
  box.style.cssText = "min-height:100vh;display:flex;gap:12px;align-items:center;justify-content:center;color:var(--y-text);font-family:system-ui,sans-serif;";
  const msg = document.createElement("span");
  msg.textContent = "Yubeos could not load the interface. Reload the page.";
  const btn = document.createElement("button");
  btn.type = "button";
  btn.textContent = "Reload";
  btn.addEventListener("click", () => window.location.reload());
  box.append(msg, btn);
  root.append(box);
});
