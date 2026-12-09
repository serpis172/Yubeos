import type { components } from "./api.gen";

export type SystemInfo = components["schemas"]["SystemInfo"];
export type Problem = components["schemas"]["Problem"];
export type Me = components["schemas"]["Me"];
export type Factors = components["schemas"]["Factors"];
export type Passkey = components["schemas"]["Passkey"];
export type Device = components["schemas"]["Device"];
export type RemoteStatus = components["schemas"]["RemoteStatus"];
export type Addon = components["schemas"]["Addon"];
export type AddonList = components["schemas"]["AddonList"];
export type Preferences = components["schemas"]["Preferences"];
export type TerminalSession = components["schemas"]["TerminalSession"];
export type TerminalSessionList = components["schemas"]["TerminalSessionList"];
export type MetricCatalog = components["schemas"]["MetricCatalog"];
export type MetricSnapshot = components["schemas"]["MetricSnapshot"];
export type MetricHistory = components["schemas"]["MetricHistory"];
export type MetricDevice = components["schemas"]["MetricDevice"];
export type MetricSeries = components["schemas"]["MetricSeries"];
export type WebAuthnChallenge = components["schemas"]["WebAuthnChallenge"];
export type SecondFactorChallenge = components["schemas"]["SecondFactorChallenge"];
export type AuditEntry = components["schemas"]["AuditEntry"];
export type AuditPage = components["schemas"]["AuditPage"];

/** Error carrying an RFC 9457 problem document (or a synthesized one for network/timeout failures). */
export class ApiError extends Error {
  constructor(public readonly problem: Problem) {
    super(problem.detail || problem.title);
    this.name = "ApiError";
  }
  get status(): number {
    return this.problem.status;
  }
}

export const DEFAULT_TIMEOUT_MS = 15_000;

let csrfToken = "";
/** Set after login/`/auth/me` (Phase 1). Sent on every non-GET request. */
export function setCsrfToken(token: string): void {
  csrfToken = token;
}

export interface ApiOptions extends Omit<RequestInit, "signal"> {
  /** Receives the HTTP status of a successful response (used where 200 and 202 differ). */
  onStatus?: (status: number) => void;
  /** Caller cancellation (e.g. React Query). Combined with the timeout. */
  signal?: AbortSignal;
  /** Milliseconds before the request is aborted; 0 disables. */
  timeoutMs?: number;
}

function networkProblem(title: string, detail: string, status: number): Problem {
  return { type: "about:blank", title, status, detail };
}

/** AbortSignal.timeout with a fallback for environments that lack it (older browsers, jsdom). */
function timeoutSignal(ms: number): AbortSignal {
  if (typeof AbortSignal.timeout === "function") return AbortSignal.timeout(ms);
  const ac = new AbortController();
  setTimeout(() => ac.abort(new DOMException("Timed out", "TimeoutError")), ms);
  return ac.signal;
}

/** AbortSignal.any with a fallback. */
function anySignal(signals: AbortSignal[]): AbortSignal {
  if (signals.length === 1) return signals[0]!;
  if (typeof AbortSignal.any === "function") return AbortSignal.any(signals);
  const ac = new AbortController();
  for (const s of signals) {
    if (s.aborted) { ac.abort(s.reason); break; }
    s.addEventListener("abort", () => ac.abort(s.reason), { once: true });
  }
  return ac.signal;
}

export async function api<T>(path: string, init: ApiOptions = {}): Promise<T> {
  const { signal, timeoutMs = DEFAULT_TIMEOUT_MS, onStatus, ...rest } = init;
  const method = (rest.method ?? "GET").toUpperCase();
  const headers = new Headers(rest.headers);
  headers.set("Accept", "application/json");
  if (method !== "GET" && method !== "HEAD" && csrfToken) headers.set("X-Yubeos-CSRF", csrfToken);

  const signals: AbortSignal[] = [];
  if (signal) signals.push(signal);
  if (timeoutMs > 0) signals.push(timeoutSignal(timeoutMs));
  const combined = signals.length > 0 ? anySignal(signals) : undefined;

  let res: Response;
  try {
    res = await fetch(`/api/v1${path}`, { ...rest, headers, credentials: "same-origin", signal: combined });
  } catch (e) {
    if (signal?.aborted) throw e; // caller cancelled: let it propagate untouched
    const timedOut = e instanceof DOMException && e.name === "TimeoutError";
    throw new ApiError(
      networkProblem(timedOut ? "Request timed out" : "Network error", timedOut ? `No response within ${timeoutMs} ms` : "The server could not be reached", 0),
    );
  }

  if (!res.ok) {
    let problem: Problem;
    try {
      problem = (await res.json()) as Problem;
    } catch {
      problem = networkProblem(res.statusText || "Request failed", "", res.status);
    }
    throw new ApiError(problem);
  }
  onStatus?.(res.status);
  if (res.status === 204 || res.status === 205 || res.headers.get("Content-Length") === "0") return undefined as T;
  if (!(res.headers.get("Content-Type") ?? "").includes("json")) return undefined as T;
  return (await res.json()) as T;
}

export const getSystemInfo = (signal?: AbortSignal) => api<SystemInfo>("/system/info", { signal });

// ---- audit viewer (docs/ROADMAP.md Item 12) ----------------------------------------------------------------------
export interface AuditFilters {
  actor?: string;
  action?: string;
  /** RFC 3339 timestamp; the API also accepts Unix milliseconds. */
  from?: string;
  to?: string;
  cursor?: string;
  limit?: number;
}

function auditQuery(f: AuditFilters, format?: "ndjson" | "csv"): string {
  const q = new URLSearchParams();
  for (const key of ["actor", "action", "from", "to", "cursor"] as const) {
    const v = f[key];
    if (v) q.set(key, v);
  }
  if (f.limit) q.set("limit", String(f.limit));
  if (format) q.set("format", format);
  return q.toString();
}

/** One page of the hash-chained audit log, oldest first, with the chain check for those rows. */
export const getAudit = (f: AuditFilters, signal?: AbortSignal) =>
  api<AuditPage>(`/audit?${auditQuery(f)}`, { signal });

/** Per-source freshness for the admin Sources panel (docs/modules/repo-papers.md §1). */
export type RepoPaperSource = { name: string; enabled: boolean; lastFetch?: string; lastError?: string };
export const getRepoSources = (signal?: AbortSignal) =>
  api<{ items: RepoPaperSource[] }>("/repopapers/sources", { signal });
/** Turns one source on or off; the next refresh skips a disabled source and cached items stay. */
export const setRepoSource = (name: string, enabled: boolean) =>
  api<{ items: RepoPaperSource[] }>("/repopapers/sources", { ...json({ name, enabled }), method: "PATCH" });

/** A download link for the same filtered page as NDJSON or CSV (the session cookie authorises it). */
export const auditExportUrl = (f: AuditFilters, format: "ndjson" | "csv") =>
  `/api/v1/audit?${auditQuery(f, format)}`;

// ---- health alerts and unit logs (docs/ROADMAP.md Items 5 and 12) ------------------------------------------------
export type Alert = components["schemas"]["Alert"];
export type AlertList = components["schemas"]["AlertList"];
export type AlertSync = components["schemas"]["AlertSync"];
export type NotificationSettings = components["schemas"]["NotificationSettings"];
export type SMTPSettings = components["schemas"]["SMTPSettings"];
export type SMTPSettingsInput = components["schemas"]["SMTPSettingsInput"];
export type UnitLogs = components["schemas"]["UnitLogs"];

/** The inbox (state "open", the default) or the history too. */
export const getAlerts = (state: "open" | "all" = "open", signal?: AbortSignal) =>
  api<AlertList>(`/alerts?state=${state}`, { signal });
export const checkAlerts = () => api<AlertSync>("/alerts/check", { method: "POST" });
export const acknowledgeAlert = (id: number) => api<Alert>(`/alerts/${id}/ack`, { method: "POST" });
export const silenceAlert = (id: number, hours: number) => api<Alert>(`/alerts/${id}/silence`, json({ hours }));
export const getNotificationSettings = (signal?: AbortSignal) =>
  api<NotificationSettings>("/settings/notifications", { signal });
/** An omitted `webhookUrl` keeps the current one; "" disables delivery. */
export const setNotificationSettings = (input: { webhookUrl?: string; minSeverity?: "warning" | "critical" }) =>
  api<NotificationSettings>("/settings/notifications", { ...json(input), method: "PUT" });
export const getSMTPSettings = (signal?: AbortSignal) => api<SMTPSettings>("/settings/smtp", { signal });
/** An empty `host` disables mail; an empty `password` keeps the stored one. */
export const setSMTPSettings = (input: SMTPSettingsInput) =>
  api<SMTPSettings>("/settings/smtp", { ...json(input), method: "PUT" });
export const getUnitLogs = (unit: string, lines: number, signal?: AbortSignal) =>
  api<UnitLogs>(`/system/logs?unit=${encodeURIComponent(unit)}&lines=${lines}`, { signal });

/** Queues a backup archive for the next start (docs/ROADMAP.md Item 8). It is verified before it is accepted. */
export type RestoreQueued = { queued: boolean; schemaVersion: number; appVersion: string; restart: string };
export type Job = components["schemas"]["Job"];
export const listJobs = (state: string, limit: number, signal?: AbortSignal) =>
  api<{ items: Job[] }>(`/jobs?state=${encodeURIComponent(state)}&limit=${limit}`, { signal });
export const getJob = (id: string, signal?: AbortSignal) => api<Job>(`/jobs/${encodeURIComponent(id)}`, { signal });
export const cancelJob = (id: string) => api<Job>(`/jobs/${encodeURIComponent(id)}/cancel`, { method: "POST" });
/** Writes the state archive now and answers with the job that does it. */
export const startBackup = () => api<Job>("/backups", { method: "POST" });
export const applyPolicies = () => api<{ jobId: string; kind: string }>("/storage/policies/apply", { method: "POST" });

export const uploadRestore = (file: File, typed: string) => {
  const body = new FormData();
  body.set("archive", file);
  body.set("typed", typed);
  return api<RestoreQueued>("/system/restore", { method: "POST", body, timeoutMs: 120_000 });
};

export const getMe = (signal?: AbortSignal) => api<Me>("/auth/me", { signal });

const json = (body: unknown): Pick<RequestInit, "method" | "body" | "headers"> => ({
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
});

/** 200 = session created; 202 = password accepted, a second factor is needed (see SecondFactorChallenge). */
export type LoginOutcome = { me: Me; challenge?: undefined } | { me?: undefined; challenge: SecondFactorChallenge };

export async function login(username: string, password: string): Promise<LoginOutcome> {
  const res = await apiRaw<Me | SecondFactorChallenge>("/auth/login", json({ username, password }));
  return res.status === 202 ? { challenge: res.body as SecondFactorChallenge } : { me: res.body as Me };
}

/** Like api() but also exposes the status code (login answers 200 or 202). */
async function apiRaw<T>(path: string, init: ApiOptions): Promise<{ status: number; body: T }> {
  let status = 200;
  const body = await api<T>(path, { ...init, onStatus: (s: number) => { status = s; } } as ApiOptions);
  return { status, body };
}

export const logout = () => api<void>("/auth/logout", { method: "POST" });
export const setupPassword = (token: string, newPassword: string) => api<void>("/auth/setup", json({ token, newPassword }));
export const changePassword = (currentPassword: string, newPassword: string) =>
  api<void>("/auth/password", { ...json({ currentPassword, newPassword }), method: "PUT" });

// ---- second factors ---------------------------------------------------------------------------------------------
export const verifySecondFactor = (b: { challengeId: string; method: "totp" | "recovery"; code: string; trustDevice: boolean }) =>
  api<Me>("/auth/2fa/verify", json(b));
export const webauthnLoginBegin = (challengeId?: string) =>
  api<WebAuthnChallenge>("/auth/webauthn/login/begin", challengeId ? json({ challengeId }) : { method: "POST" });
export const webauthnLoginFinish = (b: { challengeId: string; trustDevice: boolean; credential: unknown }) =>
  api<Me>("/auth/webauthn/login/finish", json(b));

export const getFactors = (signal?: AbortSignal) => api<Factors>("/auth/factors", { signal });
export const totpEnroll = () => api<{ secret: string; otpauthUri: string }>("/auth/totp/enroll", { method: "POST" });
export const totpConfirm = (code: string) => api<{ codes: string[] }>("/auth/totp/confirm", json({ code }));
export const totpRemove = () => api<void>("/auth/totp", { method: "DELETE" });
export const passkeyRegisterBegin = () => api<WebAuthnChallenge>("/auth/webauthn/register/begin", { method: "POST" });
export const passkeyRegisterFinish = (b: { challengeId: string; label: string; credential: unknown }) =>
  api<Passkey>("/auth/webauthn/register/finish", json(b));
export const passkeyRemove = (id: string) => api<void>(`/auth/webauthn/${encodeURIComponent(id)}`, { method: "DELETE" });
export const regenerateRecoveryCodes = () => api<{ codes: string[] }>("/auth/recovery-codes:regenerate", { method: "POST" });

export const stepUpBegin = () => api<WebAuthnChallenge>("/auth/stepup/begin", { method: "POST" });
export const stepUp = (b: { challengeId: string; method: "totp" | "recovery" | "webauthn" | "password"; code?: string; password?: string; credential?: unknown }) =>
  api<void>("/auth/stepup", json(b));

export const listDevices = (signal?: AbortSignal) => api<{ items: Device[] }>("/auth/devices", { signal });
export const revokeDevice = (id: string) => api<void>(`/auth/devices/${encodeURIComponent(id)}`, { method: "DELETE" });
export const revokeAllDevices = () => api<void>("/auth/devices:revokeAll", { method: "POST" });

export const getRemoteStatus = (signal?: AbortSignal) => api<RemoteStatus>("/security/remote-status", { signal });
export const setLockdown = (enabled: boolean) => api<void>("/security/lockdown", json({ enabled }));

// ---- preferences and metrics -------------------------------------------------------------------------------------
export const getPreferences = (signal?: AbortSignal) => api<Preferences>("/me/preferences", { signal });
export const putPreferences = (p: Preferences) => api<Preferences>("/me/preferences", { ...json(p), method: "PUT" });

export const getMetricCatalog = (signal?: AbortSignal) => api<MetricCatalog>("/metrics/catalog", { signal });
export const getMetricSnapshot = (signal?: AbortSignal) => api<MetricSnapshot>("/metrics/snapshot", { signal });
export const getMetricHistory = (series: string, range: "5m" | "1h" | "24h" | "7d" | "30d", signal?: AbortSignal) =>
  api<MetricHistory>(`/metrics/history?series=${encodeURIComponent(series)}&range=${range}`, { signal });

export const getAddons = (signal?: AbortSignal) => api<AddonList>("/addons", { signal });

// ---- terminal --------------------------------------------------------------------------------------------------
export const listTerminalSessions = (all = false, signal?: AbortSignal) =>
  api<TerminalSessionList>(`/terminal/sessions${all ? "?all=1" : ""}`, { signal });
export const createTerminalSession = (cols: number, rows: number) => api<TerminalSession>("/terminal/sessions", json({ cols, rows }));
export const killTerminalSession = (id: string) => api<void>(`/terminal/sessions/${encodeURIComponent(id)}`, { method: "DELETE" });

/** Stored session transcripts (admin). `enabled` mirrors terminal.recordSessions. */
export type Recording = { name: string; size: number; modifiedAt: string };
export const listRecordings = (signal?: AbortSignal) =>
  api<{ items: Recording[]; enabled: boolean }>("/terminal/recordings", { signal });
/** The server removes keystroke events before sending the transcript. */
export async function getRecording(name: string, signal?: AbortSignal): Promise<string> {
  const res = await fetch(`/api/v1/terminal/recordings/${encodeURIComponent(name)}`, { credentials: "same-origin", signal });
  if (!res.ok) throw new ApiError(networkProblem("Recording failed", res.statusText, res.status));
  return res.text();
}

// ---- file explorer (Phase 4) -----------------------------------------------------------------------------------
export type FileRoot = components["schemas"]["FileRoot"];
export type FileEntry = components["schemas"]["FileEntry"];
export type FileList = components["schemas"]["FileList"];

export const getFileRoots = (signal?: AbortSignal) => api<{ roots: FileRoot[] }>("/files/roots", { signal });

export const listFiles = (root: string, path: string, opts: { limit?: number; after?: string; sort?: string } = {}, signal?: AbortSignal) => {
  const q = new URLSearchParams({ root, path });
  if (opts.limit) q.set("limit", String(opts.limit));
  if (opts.after) q.set("after", opts.after);
  if (opts.sort) q.set("sort", opts.sort);
  return api<FileList>(`/files/list?${q.toString()}`, { signal });
};

/** Direct link for the browser: the session cookie authenticates it, and Range requests work. */
export const fileDownloadUrl = (root: string, path: string) =>
  `/api/v1/files/download?${new URLSearchParams({ root, path }).toString()}`;

export const uploadFile = (root: string, path: string, name: string, file: Blob, overwrite = false) => {
  const q = new URLSearchParams({ root, path, name });
  if (overwrite) q.set("overwrite", "1");
  return api<FileEntry>(`/files/upload?${q.toString()}`, {
    method: "PUT", body: file, headers: { "Content-Type": "application/octet-stream" }, timeoutMs: 0,
  });
};

export const makeDirectory = (root: string, path: string, name: string) =>
  api<FileEntry>("/files/mkdir", { ...json({ root, path, name }) });

export const renameEntry = (root: string, path: string, name: string) =>
  api<FileEntry>("/files/rename", { ...json({ root, path, name }) });

export type FileContent = components["schemas"]["FileContent"];

/** One file for the viewer: text when it is text, plus the metadata the UI needs to decide what to show. */
export const getFileContent = (root: string, path: string, signal?: AbortSignal) =>
  api<FileContent>(`/files/content?${new URLSearchParams({ root, path }).toString()}`, { signal });

/** `etag` is the version the editor opened: the server answers 409 stale instead of losing another edit. */
export const saveFileContent = (input: { root: string; path: string; content: string; etag?: string }) =>
  api<FileContent>("/files/content", { ...json(input), method: "PUT" });

/** Unpacks a .zip that already lives in the root into `dest` (a folder inside the same root). */
export const extractArchive = (input: { root: string; path: string; dest: string; overwrite?: boolean }) =>
  api<FileEntry>("/files/extract", json(input));

export const deleteEntry = (root: string, path: string, recursive = false) =>
  api<void>(`/files?${new URLSearchParams({ root, path, ...(recursive ? { recursive: "1" } : {}) }).toString()}`, { method: "DELETE" });

/** Streams a ZIP of the selection and hands it to the browser as a download. */
export async function downloadArchive(root: string, paths: string[]): Promise<void> {
  const headers = new Headers({ "Content-Type": "application/json", Accept: "application/zip" });
  if (csrfToken) headers.set("X-Yubeos-CSRF", csrfToken);
  const res = await fetch("/api/v1/files/archive", { method: "POST", headers, body: JSON.stringify({ root, paths }), credentials: "same-origin" });
  if (!res.ok) throw new ApiError(networkProblem("Archive failed", res.statusText, res.status));
  const blob = await res.blob();
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = "yubeos-archive.zip";
  a.hidden = true;
  document.body.appendChild(a); // Firefox ignores a click on a detached link
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 60_000); // revoking at once can cancel the download in Safari/Firefox
}

// ---- disk manager (Phase 5) ------------------------------------------------------------------------------------
export type StorageCapabilities = components["schemas"]["StorageCapabilities"];
export type Disk = components["schemas"]["Disk"];
export type Pool = components["schemas"]["Pool"];
export type Dataset = components["schemas"]["Dataset"];
export type PoolPlan = components["schemas"]["PoolPlan"];
export type PoolSpec = components["schemas"]["PoolSpec"];

export const getStorageCapabilities = (signal?: AbortSignal) => api<StorageCapabilities>("/storage/capabilities", { signal });
export const listDisks = (signal?: AbortSignal) => api<{ items: Disk[] }>("/storage/disks", { signal });
export const setDiskMeta = (id: string, meta: { alias: string; tags: string[] }) =>
  api<{ alias?: string; tags: string[] }>(`/storage/disks/${encodeURIComponent(id)}`, { ...json(meta), method: "PUT" });
export const listPools = (signal?: AbortSignal) => api<{ items: Pool[] }>("/storage/pools", { signal });
export const listDatasets = (pool: string, signal?: AbortSignal) =>
  api<{ items: Dataset[] }>(`/storage/pools/${encodeURIComponent(pool)}/datasets`, { signal });
export const planPool = (spec: PoolSpec) => api<PoolPlan>("/storage/pools/plan", json(spec));
export const createPool = (planId: string, name: string) => api<PoolPlan>("/storage/pools", json({ planId, name }));
export const scrubPool = (name: string, op: "start" | "stop" = "start") =>
  api<void>(`/storage/pools/${encodeURIComponent(name)}/scrub`, json({ op }));
export const destroyPool = (name: string) =>
  api<void>(`/storage/pools/${encodeURIComponent(name)}?${new URLSearchParams({ name }).toString()}`, { method: "DELETE" });
/** Unmounts the pool and removes it from this host; the data stays on the disks for a later `zpool import`. */
export const exportPool = (name: string, typed: string) =>
  api<void>(`/storage/pools/${encodeURIComponent(name)}/export`, json({ name: typed }));

// ---- sharing (Phase 6) ------------------------------------------------------------------------------------------
export type Share = components["schemas"]["Share"];
export type ShareDrift = components["schemas"]["ShareDrift"];
export type ShareList = components["schemas"]["ShareList"];

export const listShares = (signal?: AbortSignal) => api<ShareList>("/shares", { signal });
export const createShare = (s: Share) => api<Share>("/shares", json(s));
export const updateShare = (s: Share) => api<Share>(`/shares/${encodeURIComponent(s.id ?? "")}`, { ...json(s), method: "PUT" });
export const deleteShare = (id: string) => api<void>(`/shares/${encodeURIComponent(id)}`, { method: "DELETE" });
export const applyShares = () => api<{ drift: ShareDrift[] }>("/shares/apply", { method: "POST" });
/** Samba checks its own password database, so every user needs an SMB password before using an SMB share. */
export const getSmbUser = (signal?: AbortSignal) => api<{ user: string; passwordSet: boolean }>("/shares/smb-user", { signal });
export const setSmbPassword = (password: string) => api<void>("/shares/smb-user", { ...json({ password }), method: "PUT" });

// ---- add-ons catalogue and lifecycle (Phase 7) ------------------------------------------------------------------
export type AddonCatalogEntry = components["schemas"]["AddonCatalogEntry"];
export type AddonCatalogList = components["schemas"]["AddonCatalogList"];
export type AddonManifest = components["schemas"]["AddonManifest"];

export type AddonStoreApp = components["schemas"]["AddonStoreApp"];
export type AddonStoreList = components["schemas"]["AddonStoreList"];
export type AddonLogs = components["schemas"]["AddonLogs"];

export const getAddonCatalog = (signal?: AbortSignal) => api<AddonCatalogList>("/addons/catalog", { signal });
/** CasaOS-format app store: every app the CasaOS store publishes, converted into a Yubeos add-on. */
export const getAddonStore = (signal?: AbortSignal) => api<AddonStoreList>("/addons/store", { signal });
export const getAddonLogs = (id: string, lines = 200, signal?: AbortSignal) =>
  api<AddonLogs>(`/addons/${encodeURIComponent(id)}/logs?lines=${lines}`, { signal });
export const getAddonManifest = (id: string, signal?: AbortSignal) =>
  api<AddonManifest>(`/addons/${encodeURIComponent(id)}/manifest`, { signal });
export const addonAction = (id: string, action: string, values: Record<string, string> = {}, acceptPermissions = false) =>
  api<unknown>(`/addons/${encodeURIComponent(id)}/action`, json({ action, values, acceptPermissions }));
/** Installs an add-on from a pasted compose file through the same audit the store apps go through. */
export const importAddon = (input: { id?: string; name?: string; compose: string; acceptPermissions?: boolean }) =>
  api<AddonManifest>("/addons/import", json(input));
export const removeAddon = (id: string, deleteData = false) =>
  api<void>(`/addons/${encodeURIComponent(id)}${deleteData ? "?deleteData=1" : ""}`, { method: "DELETE" });

// ---- repo-papers (Phase 8) --------------------------------------------------------------------------------------
export type RepoItem = components["schemas"]["RepoItem"];
export type PaperItem = components["schemas"]["PaperItem"];
export type Topic = components["schemas"]["Topic"];
export type RepoList = components["schemas"]["RepoList"];
export type PaperList = components["schemas"]["PaperList"];

export const getRepos = (window: string, topic: string, sort: string, signal?: AbortSignal) =>
  api<RepoList>(`/repopapers/repos?${new URLSearchParams({ window, topic, sort }).toString()}`, { signal });
export const getPapers = (window: string, topic: string, sort: string, signal?: AbortSignal) =>
  api<PaperList>(`/repopapers/papers?${new URLSearchParams({ window, topic, sort }).toString()}`, { signal });
export const getTopics = (signal?: AbortSignal) => api<{ items: Topic[] }>("/repopapers/topics", { signal });
export const setRepoState = (itemId: string, state: "saved" | "hidden" | "read" | "") =>
  api<void>("/repopapers/state", { ...json({ itemId, state }), method: "PUT" });
export const refreshRepoPapers = () => api<{ ok: boolean; error?: string }>("/repopapers/refresh", { method: "POST" });

// ---- virtual machines ------------------------------------------------------------------------------------------
export type VM = components["schemas"]["VM"];
export type VMList = components["schemas"]["VMList"];
export type VMHost = components["schemas"]["VMHost"];
export type VMCreate = components["schemas"]["VMCreate"];

export const listVMs = (signal?: AbortSignal) => api<VMList>("/vms", { signal });
export const getVMHost = (signal?: AbortSignal) => api<VMHost>("/vms/host", { signal });
export const createVM = (spec: VMCreate) => api<VM>("/vms", json(spec));
export const vmAction = (name: string, action: "start" | "shutdown" | "stop" | "reboot") =>
  api<{ name: string; action: string }>(`/vms/${encodeURIComponent(name)}/action`, json({ action }));
export const deleteVM = (name: string, typed: string) =>
  api<void>(`/vms/${encodeURIComponent(name)}?${new URLSearchParams({ name: typed }).toString()}`, { method: "DELETE" });
export type VMConsoleTicket = components["schemas"]["VMConsoleTicket"];
export const openVMConsole = (name: string) =>
  api<VMConsoleTicket>(`/vms/${encodeURIComponent(name)}/console`, { method: "POST" });

// ---- API tokens (TD-021) ----------------------------------------------------------------------------------------
export type ApiToken = components["schemas"]["ApiToken"];
export type ApiTokenCreated = components["schemas"]["ApiTokenCreated"];

export const listApiTokens = (signal?: AbortSignal) => api<ApiToken[]>("/auth/tokens", { signal });

// ---- access management (docs/modules/access.md) -----------------------------------------------------------------
export type AccessLevel = components["schemas"]["AccessLevel"];
export type AccessGroup = components["schemas"]["AccessGroup"];
export type AccessUser = components["schemas"]["AccessUser"];
export type AccessRule = components["schemas"]["AccessRule"];
export type AccessOverview = components["schemas"]["AccessOverview"];

export const getAccess = (signal?: AbortSignal) => api<AccessOverview>("/access", { signal });
export const createAccessGroup = (name: string, description: string) =>
  api<AccessGroup>("/access/groups", json({ name, description }));
export const deleteAccessGroup = (name: string) =>
  api<void>(`/access/groups/${encodeURIComponent(name)}`, { method: "DELETE" });
export const addAccessGroupMember = (group: string, user: string) =>
  api<void>(`/access/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(user)}`, { method: "PUT" });
export const removeAccessGroupMember = (group: string, user: string) =>
  api<void>(`/access/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(user)}`, { method: "DELETE" });
export const setAccessRule = (r: { root: string; path: string; subjectKind: "user" | "group"; subject: string; level: AccessLevel }) =>
  api<AccessRule>("/access/rules", { ...json(r), method: "PUT" });
export const deleteAccessRule = (id: number) => api<void>(`/access/rules/${id}`, { method: "DELETE" });
export const setAccessModules = (subjectKind: "user" | "group", subject: string, denied: string[]) =>
  api<void>("/access/modules", { ...json({ subjectKind, subject, denied }), method: "PUT" });
export const setAccessTags = (subjectKind: "user" | "group", subject: string, tags: string[]) =>
  api<void>("/access/tags", { ...json({ subjectKind, subject, tags }), method: "PUT" });

// ---- Yubeos accounts (docs/AUTHENTICATION.md §9) ----------------------------------------------------------------
export type Account = components["schemas"]["Account"];
export type AccountList = components["schemas"]["AccountList"];
export type AccountInput = components["schemas"]["AccountInput"];
export type AccountPatch = components["schemas"]["AccountPatch"];

export const listUsers = (signal?: AbortSignal) => api<AccountList>("/users", { signal });
export const deleteLinuxAccount = (account: string) =>
  api<void>(`/linux-accounts/${encodeURIComponent(account)}`, { method: "DELETE" });
export const createUser = (input: AccountInput) => api<Account>("/users", json(input));
export const updateUser = (username: string, patch: AccountPatch) =>
  api<Account>(`/users/${encodeURIComponent(username)}`, { ...json(patch), method: "PATCH" });
export const resetUserPassword = (username: string, password: string) =>
  api<void>(`/users/${encodeURIComponent(username)}/password`, { ...json({ password }), method: "PUT" });
export const deleteUser = (username: string) =>
  api<void>(`/users/${encodeURIComponent(username)}`, { method: "DELETE" });

// ---- personal repo-papers library -------------------------------------------------------------------------------
export type LibraryItem = components["schemas"]["LibraryItem"];
export type LibraryItemInput = components["schemas"]["LibraryItemInput"];

export const listLibrary = (q: string, tag: string, sort: "recent" | "oldest" | "title", signal?: AbortSignal) => {
  const params = new URLSearchParams({ sort });
  if (q) params.set("q", q);
  if (tag) params.set("tag", tag);
  return api<{ items: LibraryItem[] }>(`/repopapers/library?${params.toString()}`, { signal });
};
export const addLibraryItem = (item: LibraryItemInput) => api<LibraryItem>("/repopapers/library", json(item));
export const updateLibraryItem = (id: number, item: LibraryItemInput) =>
  api<LibraryItem>(`/repopapers/library/${id}`, { ...json(item), method: "PUT" });
export const deleteLibraryItem = (id: number) => api<void>(`/repopapers/library/${id}`, { method: "DELETE" });
export const createApiToken = (name: string, scopes: string[], expiresInDays: number) =>
  api<ApiTokenCreated>("/auth/tokens", json({ name, scopes, expiresInDays }));
export const revokeApiToken = (id: string) => api<void>(`/auth/tokens/${encodeURIComponent(id)}`, { method: "DELETE" });

// ---- datasets, snapshots and retention (docs/ROADMAP.md Item 6) ---------------------------------------------------
export type DatasetInfo = components["schemas"]["Dataset"];
export type StorageSnapshot = components["schemas"]["StorageSnapshot"];
export type SnapshotPolicy = components["schemas"]["SnapshotPolicy"];
export type SnapshotChange = components["schemas"]["SnapshotChange"];
export type SnapshotFileRestore = components["schemas"]["SnapshotFileRestore"];

export const createDataset = (input: { pool: string; name: string; quotaBytes?: number; compression?: string }) =>
  api<DatasetInfo>("/storage/datasets", json(input));
export const setDataset = (input: { dataset: string; quotaBytes?: number; compression?: string }) =>
  api<DatasetInfo>("/storage/datasets", { ...json(input), method: "PATCH" });
export const renameDataset = (from: string, to: string, typed: string) =>
  api<{ dataset: string }>("/storage/datasets/rename", json({ from, to, typed }));
export const destroyDataset = (dataset: string, typed: string, recursive: boolean) =>
  api<void>(`/storage/datasets?dataset=${encodeURIComponent(dataset)}&typed=${encodeURIComponent(typed)}&recursive=${recursive}`,
    { method: "DELETE" });
export const listSnapshots = (dataset: string, signal?: AbortSignal) =>
  api<{ items: StorageSnapshot[] }>(`/storage/snapshots?dataset=${encodeURIComponent(dataset)}`, { signal });
export const createSnapshot = (dataset: string, name: string) =>
  api<StorageSnapshot>("/storage/snapshots", json({ dataset, name }));
export const destroySnapshot = (dataset: string, name: string, typed: string) =>
  api<void>("/storage/snapshots/destroy", json({ dataset, name, typed }));
export const rollbackSnapshot = (dataset: string, name: string, typed: string) =>
  api<{ dataset: string; snapshot: string }>("/storage/snapshots/rollback", json({ dataset, name, typed }));
export const diffSnapshot = (dataset: string, snapshot: string, signal?: AbortSignal) =>
  api<{ items: SnapshotChange[] }>(`/storage/snapshots/diff?dataset=${encodeURIComponent(dataset)}&snapshot=${encodeURIComponent(snapshot)}`, { signal });
export const restoreSnapshotFile = (dataset: string, snapshot: string, path: string, typed: string) =>
  api<SnapshotFileRestore>("/storage/snapshots/restore-file", json({ dataset, snapshot, path, typed }));
export const listPolicies = (signal?: AbortSignal) => api<{ items: SnapshotPolicy[] }>("/storage/policies", { signal });
export const setPolicy = (p: SnapshotPolicy) => api<SnapshotPolicy>("/storage/policies", { ...json(p), method: "PUT" });
export const deletePolicy = (dataset: string) =>
  api<void>(`/storage/policies?dataset=${encodeURIComponent(dataset)}`, { method: "DELETE" });
