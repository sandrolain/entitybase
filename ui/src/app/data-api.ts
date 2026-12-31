import { type ApiOptions, apiGet } from "../request";

export interface AppEntity {
  name: string;
  label: string | null;
  operations: string[];
}
export interface EntityMetadata {
  name: string;
  version: number;
  label: string | null;
  schema: unknown;
  display: {
    label: string | null;
    title: string | null;
    columns: string[];
    order: string[];
  };
  relations: {
    field: string;
    entity: string;
    kind: string;
    accessible: boolean;
  }[];
  files: {
    field: string;
    max_size: number;
    /** 0 means no limit. */
    max_count: number;
    content_types: string[];
  }[];
  secrets: { field: string; mode: "server" | "client"; max_size: number }[];
  search: string[];
  indexes: { fields: string[]; array: boolean; fold: boolean }[];
  /** Whether filters and sorting on fields without an index are allowed. */
  unindexed: boolean;
  trash: boolean;
  operations: string[];
  assigned?: string[];
}
export interface RecordPermissions {
  operations: {
    read: boolean;
    update: boolean;
    delete: boolean;
    reveal: boolean;
  };
}

const entityNamePattern = /^[a-z][a-z0-9_]{0,62}$/;
export function object(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}
function string(value: unknown): value is string {
  return typeof value === "string";
}
function strings(value: unknown): value is string[] {
  return Array.isArray(value) && value.every(string);
}
function size(value: unknown): value is number {
  return Number.isSafeInteger(value) && (value as number) >= 0;
}
function validEntity(value: unknown): value is AppEntity {
  return (
    object(value) &&
    string(value.name) &&
    entityNamePattern.test(value.name) &&
    (value.label === null || string(value.label)) &&
    Array.isArray(value.operations) &&
    value.operations.every(string)
  );
}
export function validateEntityList(value: unknown): AppEntity[] {
  if (
    !object(value) ||
    !Array.isArray(value.items) ||
    !value.items.every(validEntity)
  )
    throw new Error("Invalid entities response");
  return value.items;
}
export function validateMetadata(value: unknown): EntityMetadata {
  if (
    !object(value) ||
    !string(value.name) ||
    !entityNamePattern.test(value.name) ||
    !Number.isSafeInteger(value.version) ||
    (value.version as number) < 1 ||
    !(value.label === null || string(value.label)) ||
    !object(value.display) ||
    !(value.display.label === null || string(value.display.label)) ||
    !(value.display.title === null || string(value.display.title)) ||
    !strings(value.display.columns) ||
    !strings(value.display.order) ||
    !Array.isArray(value.relations) ||
    !value.relations.every(
      (relation) =>
        object(relation) &&
        string(relation.field) &&
        string(relation.entity) &&
        string(relation.kind) &&
        typeof relation.accessible === "boolean",
    ) ||
    !Array.isArray(value.files) ||
    !value.files.every(
      (file) =>
        object(file) &&
        string(file.field) &&
        size(file.max_size) &&
        size(file.max_count) &&
        strings(file.content_types),
    ) ||
    !Array.isArray(value.secrets) ||
    !value.secrets.every(
      (secret) =>
        object(secret) &&
        string(secret.field) &&
        ["server", "client"].includes(String(secret.mode)) &&
        size(secret.max_size),
    ) ||
    !strings(value.search) ||
    !Array.isArray(value.indexes) ||
    !value.indexes.every(
      (index) =>
        object(index) &&
        strings(index.fields) &&
        typeof index.array === "boolean" &&
        typeof index.fold === "boolean",
    ) ||
    typeof value.unindexed !== "boolean" ||
    typeof value.trash !== "boolean" ||
    !strings(value.operations) ||
    (value.assigned !== undefined && !strings(value.assigned))
  )
    throw new Error("Invalid entity metadata response");
  return value as unknown as EntityMetadata;
}
export function validatePermissions(value: unknown): RecordPermissions {
  if (!object(value) || !object(value.operations))
    throw new Error("Invalid record permissions response");
  const operations = value.operations;
  if (
    !["read", "update", "delete", "reveal"].every(
      (key) => typeof operations[key] === "boolean",
    )
  )
    throw new Error("Invalid record permissions response");
  return value as unknown as RecordPermissions;
}
export function validName(name: string) {
  if (!entityNamePattern.test(name)) throw new Error("Invalid entity name");
}
export function validId(id: string) {
  if (!id || id.includes("/") || id === "." || id === "..")
    throw new Error("Invalid record ID");
}
export async function getEntities(
  options: ApiOptions = {},
): Promise<AppEntity[]> {
  return validateEntityList(
    await apiGet("/api/v1/entities", "/api/v1/", options),
  );
}
export async function getEntityMetadata(
  entity: string,
  options: ApiOptions = {},
): Promise<EntityMetadata> {
  validName(entity);
  return validateMetadata(
    await apiGet(
      `/api/v1/entities/${encodeURIComponent(entity)}/metadata`,
      "/api/v1/",
      options,
    ),
  );
}
export async function getRecordPermissions(
  entity: string,
  id: string,
  options: ApiOptions = {},
): Promise<RecordPermissions> {
  validName(entity);
  validId(id);
  return validatePermissions(
    await apiGet(
      `/api/v1/entities/${encodeURIComponent(entity)}/${encodeURIComponent(id)}/permissions`,
      "/api/v1/",
      options,
    ),
  );
}
