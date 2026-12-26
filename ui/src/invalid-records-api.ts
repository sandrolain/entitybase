import { type ApiOptions, apiGet, isEntityName } from "./api";

export interface InvalidRecordWarning {
  path: string;
  message: string;
}

export interface InvalidRecord {
  id: string;
  revision: number;
  schema_version: number;
  created_at: string;
  updated_at: string;
  data: unknown;
  warnings?: InvalidRecordWarning[];
}

export interface InvalidRecordsPage {
  items: InvalidRecord[];
  next_cursor?: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function isWarning(value: unknown): value is InvalidRecordWarning {
  return (
    isRecord(value) &&
    typeof value.path === "string" &&
    typeof value.message === "string"
  );
}

function isPositiveInteger(value: unknown): value is number {
  return Number.isSafeInteger(value) && (value as number) >= 1;
}

function isInvalidRecord(value: unknown): value is InvalidRecord {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    isPositiveInteger(value.revision) &&
    isPositiveInteger(value.schema_version) &&
    typeof value.created_at === "string" &&
    !Number.isNaN(Date.parse(value.created_at)) &&
    typeof value.updated_at === "string" &&
    !Number.isNaN(Date.parse(value.updated_at)) &&
    Object.hasOwn(value, "data") &&
    (value.warnings === undefined ||
      (Array.isArray(value.warnings) && value.warnings.every(isWarning)))
  );
}

export function validateInvalidRecordsPage(value: unknown): InvalidRecordsPage {
  if (
    !isRecord(value) ||
    !Array.isArray(value.items) ||
    !value.items.every(isInvalidRecord) ||
    (value.next_cursor !== undefined && typeof value.next_cursor !== "string")
  ) {
    throw new Error("Invalid response for the invalid records list");
  }
  return value as unknown as InvalidRecordsPage;
}

export async function apiGetInvalidRecords(
  entity: string,
  cursor: string | undefined,
  options: ApiOptions = {},
): Promise<InvalidRecordsPage> {
  if (!isEntityName(entity)) throw new Error("Invalid entity name");
  const params = new URLSearchParams({ limit: "50" });
  if (cursor) params.set("cursor", cursor);
  const response = await apiGet(
    `/_admin/v1/entities/${entity}/invalid?${params.toString()}`,
    options,
  );
  return validateInvalidRecordsPage(response);
}
