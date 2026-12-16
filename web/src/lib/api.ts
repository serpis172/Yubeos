import type { components } from "./api.gen";

/** RFC 9457 problem document, from api.gen.ts (`components.schemas.Problem`). */
export type Problem = components["schemas"]["Problem"];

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

/**
 * One request with the session cookie, the CSRF header on state-changing methods, a timeout and problem+json
 * handling. This file is the transport layer only: endpoint functions and their types live in `client.ts`, derived
 * from `api.gen.ts` (ROADMAP A-E07).
 */
async function request(path: string, init: ApiOptions, accept?: string): Promise<Response> {
  const { signal, timeoutMs = DEFAULT_TIMEOUT_MS, ...rest } = init;
  delete rest.onStatus;
  const method = (rest.method ?? "GET").toUpperCase();
  const headers = new Headers(rest.headers);
  if (accept) headers.set("Accept", accept);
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
  return res;
}

/** Parses the JSON body of a successful response; 204/205 or a non-JSON content type returns undefined. */
export async function api<T>(path: string, init: ApiOptions = {}): Promise<T> {
  const { onStatus, ...rest } = init;
  const res = await request(path, rest, "application/json");
  onStatus?.(res.status);
  if (res.status === 204 || res.status === 205 || res.headers.get("Content-Length") === "0") return undefined as T;
  if (!(res.headers.get("Content-Type") ?? "").includes("json")) return undefined as T;
  return (await res.json()) as T;
}

/** Like api() but also exposes the status code (login answers 200 or 202). */
export async function apiRaw<T>(path: string, init: ApiOptions): Promise<{ status: number; body: T }> {
  let status = 200;
  const body = await api<T>(path, { ...init, onStatus: (s: number) => { status = s; init.onStatus?.(s); } });
  return { status, body };
}

/** A plain-text response (the asciicast transcript, for example). */
export async function apiText(path: string, init: ApiOptions = {}): Promise<string> {
  const res = await request(path, init);
  return res.text();
}

/** A binary response (the streamed ZIP archive). */
export async function apiBlob(path: string, init: ApiOptions = {}): Promise<Blob> {
  const res = await request(path, init);
  return res.blob();
}

/** POST with a JSON body; spread it and override `method` for PUT/PATCH. */
export const json = (body: unknown): Pick<RequestInit, "method" | "body" | "headers"> => ({
  method: "POST",
  headers: { "Content-Type": "application/json" },
  body: JSON.stringify(body),
});
