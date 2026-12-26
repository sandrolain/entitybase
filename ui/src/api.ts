import { clearSession, getSession } from "./auth";

export interface ApiOptions {
  fetcher?: typeof fetch;
  authDisabled?: boolean;
  signal?: AbortSignal;
}

export class ApiError extends Error {
  readonly status: number;
  readonly title: string;
  readonly requestId: string | null;
  readonly retryAfter: string | null;

  constructor(response: Response, title: string) {
    super(title || `Request failed (${response.status})`);
    this.name = "ApiError";
    this.status = response.status;
    this.title = title || `Request failed (${response.status})`;
    this.requestId = response.headers.get("X-Request-ID");
    this.retryAfter = response.headers.get("Retry-After");
  }
}

export async function apiGet<T>(
  path: string,
  options: ApiOptions = {},
): Promise<T> {
  const { fetcher = fetch, authDisabled = false, signal } = options;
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
    !url.pathname.startsWith("/_admin/v1/") ||
    url.pathname !== rawPath
  ) {
    throw new Error("API path is not allowed");
  }
  const session = getSession();
  if (!session && !authDisabled) throw new Error("Authentication required");
  const headers: Record<string, string> = { Accept: "application/json" };
  if (session) headers.Authorization = `Bearer ${session.accessToken}`;
  const response = await fetcher(path, {
    method: "GET",
    credentials: "omit",
    redirect: "error",
    headers,
    cache: "no-store",
    signal,
  });
  if (response.status === 401) {
    if (session && getSession() === session) {
      clearSession(session);
      window.dispatchEvent(new Event("admin-session-expired"));
    }
  }
  if (!response.ok) {
    let title = response.statusText;
    try {
      const body: unknown = await response.json();
      if (
        body &&
        typeof body === "object" &&
        "title" in body &&
        typeof body.title === "string"
      ) {
        title = body.title;
      }
    } catch {
      // The response body is optional.
    }
    throw new ApiError(response, title);
  }
  return (await response.json()) as T;
}

export async function apiGetEntities(
  options: ApiOptions = {},
): Promise<unknown[]> {
  const result: unknown = await apiGet("/_admin/v1/entities", options);
  if (!Array.isArray(result)) throw new Error("Invalid entities response");
  return result;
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
