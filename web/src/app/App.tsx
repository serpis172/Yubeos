import { lazy, Suspense, useState, type ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import { RequireAuth } from "../auth/RequireAuth";
import { SetupPage } from "../auth/SetupPage";
import { DashboardPage } from "../pages/DashboardPage";
import { PrefsProvider } from "../prefs/PrefsProvider";
import { Placeholder } from "../pages/Placeholder";
import { Shell } from "../shell/Shell";
import { allNavItems } from "../shell/nav";
import { retryFailedLang, useI18nFailure, useT } from "../i18n";
import { ErrorBoundary } from "./ErrorBoundary";
import { Skeleton } from "../components/Skeleton";
import { ToastProvider } from "../components/Toast";

// Only the dashboard and the sign-in/setup pages are in the initial chunk. Every other page loads on first visit
// (A-E01/A-14): the terminal brings xterm.js with it, and the disk, file and add-on pages bring their own code.
const TerminalPage = lazy(() => import("../terminal/TerminalPage").then((m) => ({ default: m.TerminalPage })));
const FilesPage = lazy(() => import("../files/FilesPage").then((m) => ({ default: m.FilesPage })));
const DisksPage = lazy(() => import("../storage/DisksPage").then((m) => ({ default: m.DisksPage })));
const SharingPage = lazy(() => import("../shares/SharingPage").then((m) => ({ default: m.SharingPage })));
const AddonsPage = lazy(() => import("../pages/AddonsPage").then((m) => ({ default: m.AddonsPage })));
const RepoPapersPage = lazy(() => import("../repopapers/RepoPapersPage").then((m) => ({ default: m.RepoPapersPage })));
const VMsPage = lazy(() => import("../vms/VMsPage").then((m) => ({ default: m.VMsPage })));
const AlertsPage = lazy(() => import("../alerts/AlertsPage").then((m) => ({ default: m.AlertsPage })));
const AppearancePage = lazy(() => import("../pages/AppearancePage").then((m) => ({ default: m.AppearancePage })));
const SecurityPage = lazy(() => import("../pages/SecurityPage").then((m) => ({ default: m.SecurityPage })));
const AccessPage = lazy(() => import("../access/AccessPage").then((m) => ({ default: m.AccessPage })));
const SystemPage = lazy(() => import("../pages/SystemPage").then((m) => ({ default: m.SystemPage })));
const AuditPage = lazy(() => import("../audit/AuditPage").then((m) => ({ default: m.AuditPage })));

/** Reserves the page area while a route chunk downloads, so the shell does not jump. */
function PageFallback() {
  const t = useT();
  return <Skeleton lines={5} label={t("shell.loading")} />;
}

const page = (element: ReactNode) => <Suspense fallback={<PageFallback />}>{element}</Suspense>;

const newClient = () => new QueryClient({ defaultOptions: { queries: { staleTime: 5_000, refetchOnWindowFocus: false } } });

/** A language chunk that failed to load leaves the UI usable and offers an actionable retry (A-I21). */
function I18nBanner() {
  const t = useT();
  const failed = useI18nFailure();
  if (!failed) return null;
  return (
    <div role="alert" style={{ display: "flex", gap: 8, alignItems: "center", justifyContent: "center", padding: "8px 12px",
      background: "var(--y-surface-2)", color: "var(--y-text)", borderBottom: "1px solid var(--y-border)" }}>
      <span>{t("i18n.loadFailed")}</span>
      <button type="button" onClick={() => void retryFailedLang()}>{t("shell.retry")}</button>
    </div>
  );
}

export function App() {
  const [queryClient] = useState(newClient); // one cache per app instance (isolated in tests, discarded on sign-out)
  return (
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <ToastProvider>
            <I18nBanner />
            <Routes>
            <Route path="/setup" element={<SetupPage />} />
            <Route element={<RequireAuth />}>
              <Route element={<PrefsProvider><Shell /></PrefsProvider>}>
                <Route path="/" element={<DashboardPage />} />
                <Route path="/alerts" element={page(<AlertsPage />)} />
                <Route path="/settings/appearance" element={page(<AppearancePage />)} />
                <Route path="/settings/security" element={page(<SecurityPage />)} />
                <Route path="/settings/access" element={page(<AccessPage />)} />
                <Route path="/settings/system" element={page(<SystemPage />)} />
                <Route path="/audit" element={page(<AuditPage />)} />
                <Route path="/addons" element={page(<AddonsPage />)} />
                <Route path="/files" element={page(<FilesPage />)} />
                <Route path="/disks" element={page(<DisksPage />)} />
                <Route path="/sharing" element={page(<SharingPage />)} />
                <Route path="/repo-papers" element={page(<RepoPapersPage />)} />
                <Route path="/terminal" element={page(<TerminalPage />)} />
                <Route path="/vms" element={page(<VMsPage />)} />
                {allNavItems.filter((i) => !["alerts", "appearance", "security", "access", "system", "audit", "dashboard", "addons", "terminal", "files", "disks", "sharing", "repo-papers", "vms"].includes(i.id)).map((i) => <Route key={i.id} path={i.to} element={<Placeholder />} />)}
                <Route path="*" element={<Placeholder />} />
              </Route>
            </Route>
            </Routes>
          </ToastProvider>
        </BrowserRouter>
      </QueryClientProvider>
    </ErrorBoundary>
  );
}
