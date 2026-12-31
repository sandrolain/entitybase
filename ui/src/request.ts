import { clearSession, getSession, isSessionExpired } from "./auth";
import { parseJson } from "./json";

export interface ApiOptions {
  fetcher?: typeof fetch;
  authDisabled?: boolean;
  signal?: AbortSignal;
  /** A refused read ends the session: only where the whole API needs one role. */
  refusalEndsSession?: boolean;
}

export class ApiError extends Error {
  readonly status: number;
  readonly title: string;
  readonly requestId: string | null;
  readonly retryAfter: string | null;
  readonly details: Record<string, unknown>;

  constructor(
    response: Response,
    title: string,
    details: Record<string, unknown> = {},
  ) {
    super(title || `Request failed (${response.status})`);
    this.name = "ApiError";
    this.status = response.status;
    this.title = title || `Request failed (${response.status})`;
    this.requestId = response.headers.get("X-Request-ID");
    this.retryAfter = response.headers.get("Retry-After");
    this.details = details;
  }
}

/** The request got no usable answer: no network, or a proxy that redirects to its sign-in. */
export class UnreachableError extends Error {
  constructor(cause: unknown) {
    super(
      "The server could not be reached. If you signed in through a proxy, that session may have expired: sign in again from another tab, then retry here.",
      { cause },
    );
    this.name = "UnreachableError";
  }
}

export interface Write {
  method: "POST" | "PUT" | "PATCH" | "DELETE";
  /** Serialized by the caller, because raw numbers must keep their spelling. */
  json?: string;
  /** Raw request body, for multipart uploads. */
  body?: BodyInit;
  /** Defaults to application/json. */
  contentType?: string;
  ifMatch?: number;
}

export function apiGet<T>(
  path: string,
  prefix: string,
  options: ApiOptions = {},
): Promise<T> {
  return request(path, prefix, options);
}

/** Reads a protected binary response through the same URL and session checks. */
export async function apiBlob(
  path: string,
  prefix: string,
  options: ApiOptions = {},
): Promise<Blob> {
  const response = await send(path, prefix, options);
  if (!response.ok) throw await responseError(response);
  return response.blob();
}

/** Sends a change once: a lost answer does not tell whether it was applied. */
export function apiWrite<T>(
  path: string,
  prefix: string,
  write: Write,
  options: ApiOptions = {},
): Promise<T> {
  return request(path, prefix, options, write);
}

async function request<T>(
  path: string,
  prefix: string,
  options: ApiOptions,
  write?: Write,
): Promise<T> {
  const response = await send(path, prefix, options, write);
  if (!response.ok) throw await responseError(response);
  if (response.status === 204) return undefined as T;
  return parseJson(await response.text()) as T;
}

async function send(
  path: string,
  prefix: string,
  options: ApiOptions,
  write?: Write,
): Promise<Response> {
  const {
    fetcher = fetch,
    authDisabled = false,
    signal,
    refusalEndsSession = false,
  } = options;
  const origin = window.location.origin;
  let url: URL;
  try {
    url = new URL(path, origin);
  } catch {
    throw new Error("API path is not allowed");
  }
  const rawPath = path.split(/[?#]/, 1)[0];
  if (
    url.origin !== origin ||
    !url.pathname.startsWith(prefix) ||
    url.pathname !== rawPath
  )
    throw new Error("API path is not allowed");
  const session = getSession();
  if (!session && !authDisabled) throw new Error("Authentication required");
  if (session && !authDisabled && isSessionExpired(session)) {
    if (getSession() === session) {
      clearSession(session);
      window.dispatchEvent(new Event("admin-session-expired"));
    }
    throw new Error("Authentication required");
  }
  const headers: Record<string, string> = { Accept: "application/json" };
  if (session) headers.Authorization = `Bearer ${session.accessToken}`;
  if (write?.json !== undefined)
    headers["Content-Type"] = write.contentType ?? "application/json";
  if (write?.ifMatch !== undefined) headers["If-Match"] = `"${write.ifMatch}"`;
  let response: Response;
  try {
    response = await fetcher(path, {
      method: write?.method ?? "GET",
      body: write?.body ?? write?.json,
      // The server ignores cookies; a proxy in front of it may need its own.
      credentials: "same-origin",
      redirect: "error",
      headers,
      cache: "no-store",
      signal,
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new UnreachableError(error);
  }
  // Publishing may need a further role, so a refused write keeps the session.
  if (
    response.status === 401 ||
    (response.status === 403 && !write && refusalEndsSession)
  ) {
    if (session && getSession() === session) {
      clearSession(session);
      window.dispatchEvent(
        new Event(
          response.status === 401
            ? "admin-session-expired"
            : "admin-access-denied",
        ),
      );
    }
  }
  return response;
}

async function responseError(response: Response): Promise<ApiError> {
  let title = response.statusText;
  let details: Record<string, unknown> = {};
  try {
    const body: unknown = parseJson(await response.text());
    if (body && typeof body === "object" && !Array.isArray(body)) {
      details = body as Record<string, unknown>;
      if (typeof details.title === "string") title = details.title;
    }
  } catch {
    /* The response body is optional. */
  }
  return new ApiError(response, title, details);
}

export function queryRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ApiError) {
    if (error.status === 429) return failureCount < 1;
    if (error.status >= 400 && error.status < 500) return false;
    return error.status >= 500 && failureCount < 1;
  }
  return failureCount < 1;
}

export function queryRetryDelay(attemptIndex: number, error: unknown): number {
  if (error instanceof ApiError && error.status === 429 && error.retryAfter) {
    const seconds = Number(error.retryAfter);
    const dateDelay = Number.isNaN(seconds)
      ? Date.parse(error.retryAfter) - Date.now()
      : seconds * 1000;
    if (Number.isFinite(dateDelay))
      return Math.max(0, Math.min(dateDelay, 30_000));
  }
  return Math.min(1000 * 2 ** attemptIndex, 30_000);
}
