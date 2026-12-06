import { lazy, Suspense, useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Route, Routes } from "react-router-dom";
import { RequireAuth } from "../auth/RequireAuth";
import { SetupPage } from "../auth/SetupPage";
import { DashboardPage } from "../pages/DashboardPage";
import { AppearancePage } from "../pages/AppearancePage";
import { PrefsProvider } from "../prefs/PrefsProvider";
import { AddonsPage } from "../pages/AddonsPage";
import { FilesPage } from "../files/FilesPage";
import { DisksPage } from "../storage/DisksPage";
import { SharingPage } from "../shares/SharingPage";
import { RepoPapersPage } from "../repopapers/RepoPapersPage";
import { VMsPage } from "../vms/VMsPage";
import { Placeholder } from "../pages/Placeholder";
import { SystemPage } from "../pages/SystemPage";
import { AuditPage } from "../audit/AuditPage";
import { SecurityPage } from "../pages/SecurityPage";
import { AccessPage } from "../access/AccessPage";
import { Shell } from "../shell/Shell";
import { allNavItems } from "../shell/nav";
import { ErrorBoundary } from "./ErrorBoundary";

// xterm.js is ~300 kB: load it only when someone opens the terminal.
const TerminalPage = lazy(() => import("../terminal/TerminalPage").then((m) => ({ default: m.TerminalPage })));

const newClient = () => new QueryClient({ defaultOptions: { queries: { staleTime: 5_000, refetchOnWindowFocus: false } } });

export function App() {
  const [queryClient] = useState(newClient); // one cache per app instance (isolated in tests, discarded on sign-out)
  return (
    <ErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <BrowserRouter>
          <Routes>
            <Route path="/setup" element={<SetupPage />} />
            <Route element={<RequireAuth />}>
              <Route element={<PrefsProvider><Shell /></PrefsProvider>}>
                <Route path="/" element={<DashboardPage />} />
                <Route path="/settings/appearance" element={<AppearancePage />} />
                <Route path="/settings/security" element={<SecurityPage />} />
                <Route path="/settings/access" element={<AccessPage />} />
                <Route path="/settings/system" element={<SystemPage />} />
                <Route path="/audit" element={<AuditPage />} />
                <Route path="/addons" element={<AddonsPage />} />
                <Route path="/files" element={<FilesPage />} />
                <Route path="/disks" element={<DisksPage />} />
                <Route path="/sharing" element={<SharingPage />} />
                <Route path="/repo-papers" element={<RepoPapersPage />} />
                <Route path="/terminal" element={<Suspense fallback={null}><TerminalPage /></Suspense>} />
                <Route path="/vms" element={<VMsPage />} />
                {allNavItems.filter((i) => !["appearance", "security", "access", "system", "audit", "dashboard", "addons", "terminal", "files", "disks", "sharing", "repo-papers", "vms"].includes(i.id)).map((i) => <Route key={i.id} path={i.to} element={<Placeholder />} />)}
                <Route path="*" element={<Placeholder />} />
              </Route>
            </Route>
          </Routes>
        </BrowserRouter>
      </QueryClientProvider>
    </ErrorBoundary>
  );
}
