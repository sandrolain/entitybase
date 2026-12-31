import { type ApiOptions, apiGet, apiWrite } from "../request";
import { object, validId, validName } from "./data-api";

export interface AppRecord {
  id: string;
  revision: number;
  schema_version: number;
  created_at: string;
  updated_at: string;
  data: Record<string, unknown>;
  expand?: Record<string, unknown>;
}
export interface RecordPage {
  items: AppRecord[];
  next_cursor: string;
  total?: number;
}
export interface ListQuery {
  filter?: unknown;
  /** Field names separated by commas, with "-" for the descending order. */
  sort?: string;
  limit?: number;
  cursor?: string;
  count?: boolean;
  expand?: string[];
  search?: string;
  match?: "words" | "substring";
}
export interface PatchOperation {
  op: "add" | "remove" | "replace" | "test";
  path: string;
  value?: unknown;
}
export type BatchOperation =
  | {
      op: "update";
      entity: string;
      id: string;
      if_match: number;
      merge: Record<string, unknown>;
    }
  | {
      op: "update";
      entity: string;
      id: string;
      if_match: number;
      json_patch: PatchOperation[];
    }
  | { op: "delete"; entity: string; id: string; if_match: number };

const PREFIX = "/api/v1/";

export function recordPath(entity: string, id?: string) {
  validName(entity);
  if (id === undefined) return `/api/v1/entities/${entity}`;
  validId(id);
  return `/api/v1/entities/${entity}/${encodeURIComponent(id)}`;
}

export function parseRecord(value: unknown): AppRecord {
  if (
    !object(value) ||
    typeof value.id !== "string" ||
    !Number.isSafeInteger(value.revision) ||
    !Number.isSafeInteger(value.schema_version) ||
    typeof value.created_at !== "string" ||
    typeof value.updated_at !== "string" ||
    !object(value.data) ||
    (value.expand !== undefined && !object(value.expand))
  )
    throw new Error("Invalid record response");
  return value as unknown as AppRecord;
}

export async function listRecords(
  entity: string,
  query: ListQuery,
  options: ApiOptions = {},
): Promise<RecordPage> {
  const value = await apiWrite(
    `${recordPath(entity)}/query`,
    PREFIX,
    { method: "POST", json: JSON.stringify(query) },
    options,
  );
  if (
    !object(value) ||
    !Array.isArray(value.items) ||
    typeof value.next_cursor !== "string" ||
    (value.total !== undefined && !Number.isSafeInteger(value.total))
  )
    throw new Error("Invalid records response");
  return {
    items: value.items.map(parseRecord),
    next_cursor: value.next_cursor,
    ...(value.total === undefined ? {} : { total: value.total as number }),
  };
}

export async function getRecord(
  entity: string,
  id: string,
  options: ApiOptions = {},
): Promise<AppRecord> {
  return parseRecord(await apiGet(recordPath(entity, id), PREFIX, options));
}

/** The answer has no data when the caller cannot read the new record. */
export function createRecord(
  entity: string,
  data: unknown,
  options: ApiOptions = {},
): Promise<unknown> {
  return apiWrite(
    recordPath(entity),
    PREFIX,
    { method: "POST", json: JSON.stringify(data) },
    options,
  );
}

export function patchRecord(
  entity: string,
  id: string,
  revision: number,
  operations: PatchOperation[],
  options: ApiOptions = {},
): Promise<unknown> {
  return apiWrite(
    recordPath(entity, id),
    PREFIX,
    {
      method: "PATCH",
      json: JSON.stringify(operations),
      contentType: "application/json-patch+json",
      ifMatch: revision,
    },
    options,
  );
}

export function deleteRecord(
  entity: string,
  id: string,
  revision: number,
  options: ApiOptions = {},
): Promise<unknown> {
  return apiWrite(
    recordPath(entity, id),
    PREFIX,
    { method: "DELETE", ifMatch: revision },
    options,
  );
}

export function batchRecords(
  operations: BatchOperation[],
  options: ApiOptions = {},
): Promise<{ results: unknown[] }> {
  if (!operations.length || operations.length > 100)
    throw new Error("A batch must contain between 1 and 100 operations");
  return apiWrite(
    "/api/v1/batch",
    PREFIX,
    {
      method: "POST",
      json: JSON.stringify({ operations }),
    },
    options,
  );
}
