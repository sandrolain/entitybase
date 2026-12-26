import { clearSession, getSession, isSessionExpired } from "./auth";
import { parseJson } from "./json";

export interface EntityVersion {
  name: string;
  version: number;
  status: "active" | "disabled";
  definition: unknown;
  hash: string;
  created_at: string;
}

export interface EntityDetail extends EntityVersion {
  versions: EntityVersion[];
}

const ENTITY_NAME = /^[a-z][a-z0-9_]{0,62}$/;

function isEntityVersion(value: unknown): value is EntityVersion {
  if (!value || typeof value !== "object") return false;
  const item = value as Record<string, unknown>;
  return (
    typeof item.name === "string" &&
    ENTITY_NAME.test(item.name) &&
    typeof item.version === "number" &&
    Number.isSafeInteger(item.version) &&
    item.version >= 1 &&
    (item.status === "active" || item.status === "disabled") &&
    Object.hasOwn(item, "definition") &&
    typeof item.hash === "string" &&
    typeof item.created_at === "string" &&
    !Number.isNaN(Date.parse(item.created_at))
  );
}

export function isEntityName(name: string): boolean {
  return ENTITY_NAME.test(name);
}

export function validateEntityDetail(value: unknown): EntityDetail {
  if (
    !isEntityVersion(value) ||
    !Array.isArray((value as unknown as Record<string, unknown>).versions)
  ) {
    throw new Error("Invalid entity response");
  }
  const versions = (value as unknown as Record<string, unknown>)
    .versions as unknown[];
  if (!versions.every(isEntityVersion))
    throw new Error("Invalid entity response");
  return { ...(value as EntityVersion), versions };
}

export function validateEntities(value: unknown): EntityVersion[] {
  if (!Array.isArray(value) || !value.every(isEntityVersion)) {
    throw new Error("Invalid entities response");
  }
  return value;
}

export async function apiGetEntity(
  name: string,
  options: ApiOptions = {},
): Promise<EntityDetail> {
  if (!isEntityName(name)) throw new Error("Invalid entity name");
  return validateEntityDetail(
    await apiGet(`/_admin/v1/entities/${name}`, options),
  );
}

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
  if (session && !authDisabled && isSessionExpired(session)) {
    if (getSession() === session) {
      clearSession(session);
      window.dispatchEvent(new Event("admin-session-expired"));
    }
    throw new Error("Authentication required");
  }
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
  if (response.status === 401 || response.status === 403) {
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
  if (!response.ok) {
    let title = response.statusText;
    try {
      const body: unknown = parseJson(await response.text());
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
  return parseJson(await response.text()) as T;
}

export async function apiGetEntities(
  options: ApiOptions = {},
): Promise<EntityVersion[]> {
  return validateEntities(await apiGet("/_admin/v1/entities", options));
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
