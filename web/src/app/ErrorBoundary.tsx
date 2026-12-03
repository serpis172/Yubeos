import { Component, type ErrorInfo, type ReactNode } from "react";
import { t } from "../i18n";

interface State { error: Error | null }

/** Last line of defence: a render crash shows a message and a reload button instead of a blank page. */
export class ErrorBoundary extends Component<{ children: ReactNode }, State> {
  override state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  override componentDidCatch(error: Error, info: ErrorInfo): void {
    console.error("UI crash:", error, info.componentStack);
  }

  override render(): ReactNode {
    if (!this.state.error) return this.props.children;
    return (
      <div role="alert" style={{ maxWidth: "40rem", margin: "4rem auto", padding: "0 1rem" }}>
        <h1>{t("crash.title")}</h1>
        <p>{t("crash.body")}</p>
        <pre style={{ whiteSpace: "pre-wrap", opacity: 0.8 }}>{this.state.error.message}</pre>
        <button type="button" onClick={() => window.location.reload()}>{t("crash.reload")}</button>
      </div>
    );
  }
}
