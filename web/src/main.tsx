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
// synchronous and no English flash reaches an Italian user.
void initI18n().then(() => {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}).catch((err) => {
  console.error("i18n: could not load the active dictionary", err);
  const root = document.getElementById("root");
  if (root) root.textContent = "Yubeos could not load. Reload the page.";
});
