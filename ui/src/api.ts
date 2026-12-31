import {
  type ApiOptions,
  apiGet as requestGet,
  apiWrite as requestWrite,
} from "./request";

export type { ApiOptions } from "./request";
export {
  ApiError,
  queryRetry,
  queryRetryDelay,
  UnreachableError,
} from "./request";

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

export interface Caller {
  subject: string;
  can_publish: boolean;
}

export async function apiGetCaller(options: ApiOptions = {}): Promise<Caller> {
  const value = await apiGet<Caller | null>("/_admin/v1/me", options);
  if (
    typeof value?.subject !== "string" ||
    typeof value.can_publish !== "boolean"
  )
    throw new Error("Invalid caller response");
  return value;
}

export function apiGet<T>(path: string, options: ApiOptions = {}): Promise<T> {
  return requestGet(path, "/_admin/v1/", {
    ...options,
    refusalEndsSession: true,
  });
}

export function apiWrite<T>(
  path: string,
  write: { method: "POST" | "PUT"; json: string; ifMatch?: number },
  options: ApiOptions = {},
): Promise<T> {
  return requestWrite(path, "/_admin/v1/", write, options);
}

export async function apiGetEntities(
  options: ApiOptions = {},
): Promise<EntityVersion[]> {
  return validateEntities(await apiGet("/_admin/v1/entities", options));
}
