import { type ApiOptions, apiBlob, apiGet, apiWrite } from "../request";
import { object, validId, validName } from "./data-api";

const PREFIX = "/api/v1/";
export interface RecordFile {
  id: string;
  field: string;
  name: string;
  content_type: string;
  size: number;
  sha256: string;
  created_at: string;
}
function parseFile(value: unknown): RecordFile {
  if (
    !object(value) ||
    typeof value.id !== "string" ||
    typeof value.field !== "string" ||
    typeof value.name !== "string" ||
    typeof value.content_type !== "string" ||
    !Number.isSafeInteger(value.size) ||
    (value.size as number) < 0 ||
    typeof value.sha256 !== "string" ||
    typeof value.created_at !== "string"
  )
    throw new Error("Invalid file response");
  return value as unknown as RecordFile;
}
function path(entity: string, id: string) {
  validName(entity);
  validId(id);
  return `/api/v1/entities/${encodeURIComponent(entity)}/${encodeURIComponent(id)}/files`;
}
export async function listFiles(
  entity: string,
  id: string,
  options: ApiOptions = {},
) {
  const value = await apiGet<unknown>(path(entity, id), PREFIX, options);
  if (!object(value) || !Array.isArray(value.items))
    throw new Error("Invalid files response");
  return value.items.map(parseFile);
}
export function uploadFile(
  entity: string,
  id: string,
  field: string,
  file: File,
  revision: number,
  options: ApiOptions = {},
) {
  const form = new FormData();
  form.append("file", file, file.name);
  return apiWrite<unknown>(
    `${path(entity, id)}/${encodeURIComponent(field)}`,
    PREFIX,
    { method: "POST", body: form, ifMatch: revision },
    options,
  ).then(parseFile);
}
export function removeFile(
  entity: string,
  id: string,
  field: string,
  fileId: string,
  revision: number,
  options: ApiOptions = {},
) {
  return apiWrite<void>(
    `${path(entity, id)}/${encodeURIComponent(field)}/${encodeURIComponent(fileId)}`,
    PREFIX,
    { method: "DELETE", ifMatch: revision },
    options,
  );
}
export function downloadFile(
  entity: string,
  id: string,
  field: string,
  fileId: string,
  options: ApiOptions = {},
) {
  return apiBlob(
    `${path(entity, id)}/${encodeURIComponent(field)}/${encodeURIComponent(fileId)}`,
    PREFIX,
    options,
  );
}

export function isAllowedFileType(type: string, allowed: string[]) {
  return (
    allowed.length === 0 ||
    allowed.some((rule) =>
      rule.endsWith("/*") ? type.startsWith(rule.slice(0, -1)) : type === rule,
    )
  );
}
export function isPreviewType(type: string) {
  return ["image/png", "image/jpeg", "image/gif", "image/webp"].includes(
    type.toLowerCase(),
  );
}
export function formatFileSize(size: number) {
  if (size < 1024) return `${size} B`;
  const units = ["KB", "MB", "GB", "TB"];
  let value = size / 1024;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${value.toFixed(value >= 10 ? 0 : 1)} ${units[unit]}`;
}
