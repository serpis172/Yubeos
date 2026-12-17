import type { components, paths } from "./api.gen";
import { ApiError, api, apiBlob, apiRaw, apiText, json, setCsrfToken } from "./api";

export { ApiError, setCsrfToken };

/**
 * The API facade (ROADMAP A-E07). Every DTO and every response type is derived from `api.gen.ts` (the OpenAPI
 * document), so a wire-format change reaches the compiler instead of drifting in a second hand-written description.
 * `api.ts` holds only the transport (ApiError, fetch sugar, CSRF, timeout).
 */
type Schemas = components["schemas"];
type Method = "get" | "post" | "put" | "patch" | "delete";

type JsonContent<T> = T extends { content: { "application/json": infer B } } ? B : never;
type JsonResponse<T> = T extends { responses: infer R } ? { [K in keyof R]: JsonContent<R[K]> }[keyof R] : never;

/** JSON body of an operation's success response, from `paths[P][M]`. */
export type ApiResult<P extends keyof paths, M extends Method> = JsonResponse<paths[P][M]>;
/** JSON body of an operation's request, from `paths[P][M]`. */
export type ApiInput<P extends keyof paths, M extends Method> =
  paths[P][M] extends { requestBody?: { content: { "application/json": infer B } } } ? B : never;
/** One named schema from `components.schemas`. */
export type Schema<K extends keyof Schemas> = Schemas[K];

// ---- DTO aliases derived from the schema section ---------------------------------------------------------------
export type SystemInfo = Schema<"SystemInfo">;
export type Problem = Schema<"Problem">;
export type Me = Schema<"Me">;
export type Factors = Schema<"Factors">;
export type Passkey = Schema<"Passkey">;
export type Device = Schema<"Device">;
export type RemoteStatus = Schema<"RemoteStatus">;
export type Addon = Schema<"Addon">;
export type AddonList = Schema<"AddonList">;
export type Preferences = Schema<"Preferences">;
export type TerminalSession = Schema<"TerminalSession">;
export type TerminalSessionList = Schema<"TerminalSessionList">;
export type MetricCatalog = Schema<"MetricCatalog">;
export type MetricSnapshot = Schema<"MetricSnapshot">;
export type MetricHistory = Schema<"MetricHistory">;
export type MetricDevice = Schema<"MetricDevice">;
export type MetricSeries = Schema<"MetricSeries">;
export type WebAuthnChallenge = Schema<"WebAuthnChallenge">;
export type SecondFactorChallenge = Schema<"SecondFactorChallenge">;
export type AuditEntry = Schema<"AuditEntry">;
export type AuditPage = Schema<"AuditPage">;
export type Alert = Schema<"Alert">;
export type AlertList = Schema<"AlertList">;
export type AlertSync = Schema<"AlertSync">;
export type NotificationSettings = Schema<"NotificationSettings">;
export type SMTPSettings = Schema<"SMTPSettings">;
export type SMTPSettingsInput = Schema<"SMTPSettingsInput">;
export type UnitLogs = Schema<"UnitLogs">;
export type Job = Schema<"Job">;
export type FileRoot = Schema<"FileRoot">;
export type FileEntry = Schema<"FileEntry">;
export type FileList = Schema<"FileList">;
export type FileContent = Schema<"FileContent">;
export type StorageCapabilities = Schema<"StorageCapabilities">;
export type Disk = Schema<"Disk">;
export type Pool = Schema<"Pool">;
export type Dataset = Schema<"Dataset">;
export type PoolPlan = Schema<"PoolPlan">;
export type PoolSpec = Schema<"PoolSpec">;
export type Share = Schema<"Share">;
export type ShareDrift = Schema<"ShareDrift">;
export type ShareList = Schema<"ShareList">;
export type AddonCatalogEntry = Schema<"AddonCatalogEntry">;
export type AddonCatalogList = Schema<"AddonCatalogList">;
export type AddonManifest = Schema<"AddonManifest">;
export type AddonStoreApp = Schema<"AddonStoreApp">;
export type AddonStoreList = Schema<"AddonStoreList">;
export type AddonLogs = Schema<"AddonLogs">;
export type RepoItem = Schema<"RepoItem">;
export type PaperItem = Schema<"PaperItem">;
export type Topic = Schema<"Topic">;
export type RepoList = Schema<"RepoList">;
export type PaperList = Schema<"PaperList">;
export type VM = Schema<"VM">;
export type VMList = Schema<"VMList">;
export type VMHost = Schema<"VMHost">;
export type VMCreate = Schema<"VMCreate">;
export type VMConsoleTicket = Schema<"VMConsoleTicket">;
export type ApiToken = Schema<"ApiToken">;
export type ApiTokenCreated = Schema<"ApiTokenCreated">;
export type AccessLevel = Schema<"AccessLevel">;
export type AccessGroup = Schema<"AccessGroup">;
export type AccessUser = Schema<"AccessUser">;
export type AccessRule = Schema<"AccessRule">;
export type AccessOverview = Schema<"AccessOverview">;
export type Account = Schema<"Account">;
export type AccountList = Schema<"AccountList">;
export type AccountInput = Schema<"AccountInput">;
export type AccountPatch = Schema<"AccountPatch">;
export type LibraryItem = Schema<"LibraryItem">;
export type LibraryItemInput = Schema<"LibraryItemInput">;
export type DatasetInfo = Schema<"Dataset">;
export type StorageSnapshot = Schema<"StorageSnapshot">;
export type SnapshotPolicy = Schema<"SnapshotPolicy">;
export type SnapshotChange = Schema<"SnapshotChange">;
export type SnapshotFileRestore = Schema<"SnapshotFileRestore">;
export type RepoPaperSource = Schema<"RepoPaperSource">;
export type AlertRule = Schema<"AlertRule">;
export type AlertRuleInput = Schema<"AlertRuleInput">;
export type AlertRuleList = Schema<"AlertRuleList">;

// ---- inline response shapes, derived from the operation itself ------------------------------------------------
type AuditQuery = NonNullable<paths["/audit"]["get"]["parameters"]["query"]>;
export type AuditFilters = Pick<AuditQuery, "actor" | "action" | "from" | "to" | "cursor" | "limit">;
export type RestoreQueued = ApiResult<"/system/restore", "post">;
type RecordingList = ApiResult<"/terminal/recordings", "get">;
export type Recording = RecordingList["items"][number];
type FileRoots = ApiResult<"/files/roots", "get">;
type ShareApplyResult = ApiResult<"/shares/apply", "post">;
type SmbUser = ApiResult<"/shares/smb-user", "get">;
type AddonActionResult = ApiResult<"/addons/{id}/action", "post">;
type RepoSources = ApiResult<"/repopapers/sources", "get">;
type RepoRefresh = ApiResult<"/repopapers/refresh", "post">;
type RepoTopics = ApiResult<"/repopapers/topics", "get">;
type LibraryList = ApiResult<"/repopapers/library", "get">;
type DiskList = ApiResult<"/storage/disks", "get">;
type PoolList = ApiResult<"/storage/pools", "get">;
type DatasetList = ApiResult<"/storage/pools/{name}/datasets", "get">;
type SnapshotList = ApiResult<"/storage/snapshots", "get">;
type SnapshotDiff = ApiResult<"/storage/snapshots/diff", "get">;
type PolicyList = ApiResult<"/storage/policies", "get">;
type JobList = ApiResult<"/jobs", "get">;
type PolicyApplyResult = ApiResult<"/storage/policies/apply", "post">;
type DatasetRenameResult = ApiResult<"/storage/datasets/rename", "post">;
type SnapshotRollbackResult = ApiResult<"/storage/snapshots/rollback", "post">;
type VMActionResult = ApiResult<"/vms/{name}/action", "post">;
type Repos = ApiResult<"/repopapers/repos", "get">;
type Papers = ApiResult<"/repopapers/papers", "get">;
type ApiTokens = ApiResult<"/auth/tokens", "get">;

export const getSystemInfo = (signal?: AbortSignal) => api<SystemInfo>("/system/info", { signal });

// ---- audit viewer (docs/ROADMAP.md Item 12) ----------------------------------------------------------------------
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
export const getRepoSources = (signal?: AbortSignal) =>
  api<RepoSources>("/repopapers/sources", { signal });
/** Turns one source on or off; the next refresh skips a disabled source and cached items stay. */
export const setRepoSource = (name: string, enabled: boolean) => {
  const body: ApiInput<"/repopapers/sources", "patch"> = { name: name as ApiInput<"/repopapers/sources", "patch">["name"], enabled };
  return api<RepoSources>("/repopapers/sources", { ...json(body), method: "PATCH" });
};

/** A download link for the same filtered page as NDJSON or CSV (the session cookie authorises it). */
export const auditExportUrl = (f: AuditFilters, format: "ndjson" | "csv") =>
  `/api/v1/audit?${auditQuery(f, format)}`;

// ---- health alerts and unit logs (docs/ROADMAP.md Items 5 and 12) ------------------------------------------------
/** The inbox (state "open", the default) or the history too. */
export const getAlerts = (state: "open" | "all" = "open", signal?: AbortSignal) =>
  api<AlertList>(`/alerts?state=${state}`, { signal });
export const checkAlerts = () => api<AlertSync>("/alerts/check", { method: "POST" });
export const acknowledgeAlert = (id: number) => api<Alert>(`/alerts/${id}/ack`, { method: "POST" });
export const silenceAlert = (id: number, hours: number) => api<Alert>(`/alerts/${id}/silence`, json({ hours }));
export const getNotificationSettings = (signal?: AbortSignal) =>
  api<NotificationSettings>("/settings/notifications", { signal });
/** An omitted `webhookUrl` keeps the current one; "" disables delivery. */
export const setNotificationSettings = (input: ApiInput<"/settings/notifications", "put">) =>
  api<NotificationSettings>("/settings/notifications", { ...json(input), method: "PUT" });
export const getAlertRules = (signal?: AbortSignal) => api<AlertRuleList>("/settings/alerts/rules", { signal });
/** Replaces one rule's setting: enabled flag, thresholds (0 = defaults) and the silence deadline in Unix ms. */
export const setAlertRule = (rule: string, input: AlertRuleInput) =>
  api<AlertRule>(`/settings/alerts/rules/${encodeURIComponent(rule)}`, { ...json(input), method: "PUT" });
export const getSMTPSettings = (signal?: AbortSignal) => api<SMTPSettings>("/settings/smtp", { signal });
/** An empty `host` disables mail; an empty `password` keeps the stored one. */
export const setSMTPSettings = (input: SMTPSettingsInput) =>
  api<SMTPSettings>("/settings/smtp", { ...json(input), method: "PUT" });
export const getUnitLogs = (unit: string, lines: number, signal?: AbortSignal) =>
  api<UnitLogs>(`/system/logs?unit=${encodeURIComponent(unit)}&lines=${lines}`, { signal });

/** Queues a backup archive for the next start (docs/ROADMAP.md Item 8). It is verified before it is accepted. */
export const listJobs = (state: string, limit: number, signal?: AbortSignal) =>
  api<JobList>(`/jobs?state=${encodeURIComponent(state)}&limit=${limit}`, { signal });
export const getJob = (id: string, signal?: AbortSignal) => api<Job>(`/jobs/${encodeURIComponent(id)}`, { signal });
export const cancelJob = (id: string) => api<Job>(`/jobs/${encodeURIComponent(id)}/cancel`, { method: "POST" });
/** Writes the state archive now and answers with the job that does it. */
export const startBackup = () => api<Job>("/backups", { method: "POST" });
export const applyPolicies = () => api<PolicyApplyResult>("/storage/policies/apply", { method: "POST" });

export const uploadRestore = (file: File, typed: string) => {
  const body = new FormData();
  body.set("archive", file);
  body.set("typed", typed);
  return api<RestoreQueued>("/system/restore", { method: "POST", body, timeoutMs: 120_000 });
};

export const getMe = (signal?: AbortSignal) => api<Me>("/auth/me", { signal });

/** 200 = session created; 202 = password accepted, a second factor is needed (see SecondFactorChallenge). */
export type LoginOutcome = { me: Me; challenge?: undefined } | { me?: undefined; challenge: SecondFactorChallenge };

export async function login(username: string, password: string): Promise<LoginOutcome> {
  const body: ApiInput<"/auth/login", "post"> = { username, password };
  const res = await apiRaw<Me | SecondFactorChallenge>("/auth/login", json(body));
  return res.status === 202 ? { challenge: res.body as SecondFactorChallenge } : { me: res.body as Me };
}

export const logout = () => api<void>("/auth/logout", { method: "POST" });
export const setupPassword = (token: string, newPassword: string) => api<void>("/auth/setup", json({ token, newPassword }));
export const changePassword = (currentPassword: string, newPassword: string) =>
  api<void>("/auth/password", { ...json({ currentPassword, newPassword }), method: "PUT" });

// ---- second factors ---------------------------------------------------------------------------------------------
export const verifySecondFactor = (b: ApiInput<"/auth/2fa/verify", "post">) =>
  api<Me>("/auth/2fa/verify", json(b));
export const webauthnLoginBegin = (challengeId?: string) =>
  api<WebAuthnChallenge>("/auth/webauthn/login/begin", challengeId ? json({ challengeId }) : { method: "POST" });
export const webauthnLoginFinish = (b: ApiInput<"/auth/webauthn/login/finish", "post">) =>
  api<Me>("/auth/webauthn/login/finish", json(b));

export const getFactors = (signal?: AbortSignal) => api<Factors>("/auth/factors", { signal });
export const totpEnroll = () => api<Schema<"TotpEnrollResponse">>("/auth/totp/enroll", { method: "POST" });
export const totpConfirm = (code: string) => api<Schema<"RecoveryCodes">>("/auth/totp/confirm", json({ code }));
export const totpRemove = () => api<void>("/auth/totp", { method: "DELETE" });
export const passkeyRegisterBegin = () => api<WebAuthnChallenge>("/auth/webauthn/register/begin", { method: "POST" });
export const passkeyRegisterFinish = (b: ApiInput<"/auth/webauthn/register/finish", "post">) =>
  api<Passkey>("/auth/webauthn/register/finish", json(b));
export const passkeyRemove = (id: string) => api<void>(`/auth/webauthn/${encodeURIComponent(id)}`, { method: "DELETE" });
export const regenerateRecoveryCodes = () => api<Schema<"RecoveryCodes">>("/auth/recovery-codes:regenerate", { method: "POST" });

export const stepUpBegin = () => api<WebAuthnChallenge>("/auth/stepup/begin", { method: "POST" });
export const stepUp = (b: ApiInput<"/auth/stepup", "post">) => api<void>("/auth/stepup", json(b));

export const listDevices = (signal?: AbortSignal) => api<Schema<"DeviceList">>("/auth/devices", { signal });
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
export const listRecordings = (signal?: AbortSignal) =>
  api<RecordingList>("/terminal/recordings", { signal });
/** The server removes keystroke events before sending the transcript. */
export async function getRecording(name: string, signal?: AbortSignal): Promise<string> {
  return apiText(`/terminal/recordings/${encodeURIComponent(name)}`, { signal });
}

// ---- file explorer (Phase 4) -----------------------------------------------------------------------------------
export const getFileRoots = (signal?: AbortSignal) => api<FileRoots>("/files/roots", { signal });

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

/** One file for the viewer: text when it is text, plus the metadata the UI needs to decide what to show. */
export const getFileContent = (root: string, path: string, signal?: AbortSignal) =>
  api<FileContent>(`/files/content?${new URLSearchParams({ root, path }).toString()}`, { signal });

/** `etag` is the version the editor opened: the server answers 409 stale instead of losing another edit. */
export const saveFileContent = (input: Schema<"FileSave">) =>
  api<FileContent>("/files/content", { ...json(input), method: "PUT" });

/** Unpacks a .zip that already lives in the root into `dest` (a folder inside the same root). */
export const extractArchive = (input: ApiInput<"/files/extract", "post">) =>
  api<FileEntry>("/files/extract", json(input));

export const deleteEntry = (root: string, path: string, recursive = false) =>
  api<void>(`/files?${new URLSearchParams({ root, path, ...(recursive ? { recursive: "1" } : {}) }).toString()}`, { method: "DELETE" });

/** Streams a ZIP of the selection and hands it to the browser as a download. */
export async function downloadArchive(root: string, paths: string[]): Promise<void> {
  // The CSRF header is added by api.ts; Accept asks for the archive instead of a problem document.
  const blob = await apiBlob("/files/archive", {
    method: "POST",
    headers: { "Content-Type": "application/json", Accept: "application/zip" },
    body: JSON.stringify({ root, paths }),
  });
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
export const getStorageCapabilities = (signal?: AbortSignal) => api<StorageCapabilities>("/storage/capabilities", { signal });
export const listDisks = (signal?: AbortSignal) => api<DiskList>("/storage/disks", { signal });
export const setDiskMeta = (id: string, meta: { alias: string; tags: string[] }) =>
  api<Schema<"DiskMeta">>(`/storage/disks/${encodeURIComponent(id)}`, { ...json(meta), method: "PUT" });
export const listPools = (signal?: AbortSignal) => api<PoolList>("/storage/pools", { signal });
export const listDatasets = (pool: string, signal?: AbortSignal) =>
  api<DatasetList>(`/storage/pools/${encodeURIComponent(pool)}/datasets`, { signal });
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
export const listShares = (signal?: AbortSignal) => api<ShareList>("/shares", { signal });
export const createShare = (s: Share) => api<Share>("/shares", json(s));
export const updateShare = (s: Share) => api<Share>(`/shares/${encodeURIComponent(s.id ?? "")}`, { ...json(s), method: "PUT" });
export const deleteShare = (id: string) => api<void>(`/shares/${encodeURIComponent(id)}`, { method: "DELETE" });
export const applyShares = () => api<ShareApplyResult>("/shares/apply", { method: "POST" });
/** Samba checks its own password database, so every user needs an SMB password before using an SMB share. */
export const getSmbUser = (signal?: AbortSignal) => api<SmbUser>("/shares/smb-user", { signal });
export const setSmbPassword = (password: string) => api<void>("/shares/smb-user", { ...json({ password }), method: "PUT" });

// ---- add-ons catalogue and lifecycle (Phase 7) ------------------------------------------------------------------
export const getAddonCatalog = (signal?: AbortSignal) => api<AddonCatalogList>("/addons/catalog", { signal });
/** CasaOS-format app store: every app the CasaOS store publishes, converted into a Yubeos add-on. */
export const getAddonStore = (signal?: AbortSignal) => api<AddonStoreList>("/addons/store", { signal });
export const getAddonLogs = (id: string, lines = 200, signal?: AbortSignal) =>
  api<AddonLogs>(`/addons/${encodeURIComponent(id)}/logs?lines=${lines}`, { signal });
export const getAddonManifest = (id: string, signal?: AbortSignal) =>
  api<AddonManifest>(`/addons/${encodeURIComponent(id)}/manifest`, { signal });
export const addonAction = (id: string, action: string, values: Record<string, string> = {}, acceptPermissions = false) =>
  api<AddonActionResult>(`/addons/${encodeURIComponent(id)}/action`, json({ action, values, acceptPermissions }));
/** Installs an add-on from a pasted compose file through the same audit the store apps go through. */
export const importAddon = (input: Schema<"AddonImport">) =>
  api<AddonManifest>("/addons/import", json(input));
export const removeAddon = (id: string, deleteData = false) =>
  api<void>(`/addons/${encodeURIComponent(id)}${deleteData ? "?deleteData=1" : ""}`, { method: "DELETE" });

// ---- repo-papers (Phase 8) --------------------------------------------------------------------------------------
export const getRepos = (window: string, topic: string, sort: string, signal?: AbortSignal) =>
  api<Repos>(`/repopapers/repos?${new URLSearchParams({ window, topic, sort }).toString()}`, { signal });
export const getPapers = (window: string, topic: string, sort: string, signal?: AbortSignal) =>
  api<Papers>(`/repopapers/papers?${new URLSearchParams({ window, topic, sort }).toString()}`, { signal });
export const getTopics = (signal?: AbortSignal) => api<RepoTopics>("/repopapers/topics", { signal });
export const setRepoState = (itemId: string, state: "saved" | "hidden" | "read" | "") =>
  api<void>("/repopapers/state", { ...json({ itemId, state }), method: "PUT" });
export const refreshRepoPapers = () => api<RepoRefresh>("/repopapers/refresh", { method: "POST" });

// ---- virtual machines ------------------------------------------------------------------------------------------
export const listVMs = (signal?: AbortSignal) => api<VMList>("/vms", { signal });
export const getVMHost = (signal?: AbortSignal) => api<VMHost>("/vms/host", { signal });
export const createVM = (spec: VMCreate) => api<VM>("/vms", json(spec));
export const vmAction = (name: string, action: Schema<"VMAction">["action"]) =>
  api<VMActionResult>(`/vms/${encodeURIComponent(name)}/action`, json({ action }));
export const deleteVM = (name: string, typed: string) =>
  api<void>(`/vms/${encodeURIComponent(name)}?${new URLSearchParams({ name: typed }).toString()}`, { method: "DELETE" });
export const openVMConsole = (name: string) =>
  api<VMConsoleTicket>(`/vms/${encodeURIComponent(name)}/console`, { method: "POST" });

// ---- API tokens (TD-021) ----------------------------------------------------------------------------------------
export const listApiTokens = (signal?: AbortSignal) => api<ApiTokens>("/auth/tokens", { signal });

// ---- access management (docs/modules/access.md) -----------------------------------------------------------------
export const getAccess = (signal?: AbortSignal) => api<AccessOverview>("/access", { signal });
export const createAccessGroup = (name: string, description: string) =>
  api<AccessGroup>("/access/groups", json({ name, description }));
export const deleteAccessGroup = (name: string) =>
  api<void>(`/access/groups/${encodeURIComponent(name)}`, { method: "DELETE" });
export const addAccessGroupMember = (group: string, user: string) =>
  api<void>(`/access/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(user)}`, { method: "PUT" });
export const removeAccessGroupMember = (group: string, user: string) =>
  api<void>(`/access/groups/${encodeURIComponent(group)}/members/${encodeURIComponent(user)}`, { method: "DELETE" });
export const setAccessRule = (r: ApiInput<"/access/rules", "put">) =>
  api<AccessRule>("/access/rules", { ...json(r), method: "PUT" });
export const deleteAccessRule = (id: number) => api<void>(`/access/rules/${id}`, { method: "DELETE" });
export const setAccessModules = (subjectKind: "user" | "group", subject: string, denied: string[]) =>
  api<void>("/access/modules", { ...json({ subjectKind, subject, denied }), method: "PUT" });
export const setAccessTags = (subjectKind: "user" | "group", subject: string, tags: string[]) =>
  api<void>("/access/tags", { ...json({ subjectKind, subject, tags }), method: "PUT" });

// ---- Yubeos accounts (docs/AUTHENTICATION.md §9) ----------------------------------------------------------------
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
export const listLibrary = (q: string, tag: string, sort: "recent" | "oldest" | "title", signal?: AbortSignal) => {
  const params = new URLSearchParams({ sort });
  if (q) params.set("q", q);
  if (tag) params.set("tag", tag);
  return api<LibraryList>(`/repopapers/library?${params.toString()}`, { signal });
};
export const addLibraryItem = (item: LibraryItemInput) => api<LibraryItem>("/repopapers/library", json(item));
export const updateLibraryItem = (id: number, item: LibraryItemInput) =>
  api<LibraryItem>(`/repopapers/library/${id}`, { ...json(item), method: "PUT" });
export const deleteLibraryItem = (id: number) => api<void>(`/repopapers/library/${id}`, { method: "DELETE" });
export const createApiToken = (name: string, scopes: Schema<"ApiTokenCreate">["scopes"], expiresInDays: number) =>
  api<ApiTokenCreated>("/auth/tokens", json({ name, scopes, expiresInDays }));
export const revokeApiToken = (id: string) => api<void>(`/auth/tokens/${encodeURIComponent(id)}`, { method: "DELETE" });

// ---- datasets, snapshots and retention (docs/ROADMAP.md Item 6) ---------------------------------------------------
export const createDataset = (input: Schema<"DatasetCreateInput">) =>
  api<DatasetInfo>("/storage/datasets", json(input));
export const setDataset = (input: Schema<"DatasetSetInput">) =>
  api<DatasetInfo>("/storage/datasets", { ...json(input), method: "PATCH" });
export const renameDataset = (from: string, to: string, typed: string) =>
  api<DatasetRenameResult>("/storage/datasets/rename", json({ from, to, typed }));
export const destroyDataset = (dataset: string, typed: string, recursive: boolean) =>
  api<void>(`/storage/datasets?dataset=${encodeURIComponent(dataset)}&typed=${encodeURIComponent(typed)}&recursive=${recursive}`,
    { method: "DELETE" });
export const listSnapshots = (dataset: string, signal?: AbortSignal) =>
  api<SnapshotList>(`/storage/snapshots?dataset=${encodeURIComponent(dataset)}`, { signal });
export const createSnapshot = (dataset: string, name: string) =>
  api<StorageSnapshot>("/storage/snapshots", json({ dataset, name }));
export const destroySnapshot = (dataset: string, name: string, typed: string) =>
  api<void>("/storage/snapshots/destroy", json({ dataset, name, typed }));
export const rollbackSnapshot = (dataset: string, name: string, typed: string) =>
  api<SnapshotRollbackResult>("/storage/snapshots/rollback", json({ dataset, name, typed }));
export const diffSnapshot = (dataset: string, snapshot: string, signal?: AbortSignal) =>
  api<SnapshotDiff>(`/storage/snapshots/diff?dataset=${encodeURIComponent(dataset)}&snapshot=${encodeURIComponent(snapshot)}`, { signal });
export const restoreSnapshotFile = (dataset: string, snapshot: string, path: string, typed: string) =>
  api<SnapshotFileRestore>("/storage/snapshots/restore-file", json({ dataset, snapshot, path, typed }));
export const listPolicies = (signal?: AbortSignal) => api<PolicyList>("/storage/policies", { signal });
export const setPolicy = (p: SnapshotPolicy) => api<SnapshotPolicy>("/storage/policies", { ...json(p), method: "PUT" });
export const deletePolicy = (dataset: string) =>
  api<void>(`/storage/policies?dataset=${encodeURIComponent(dataset)}`, { method: "DELETE" });
