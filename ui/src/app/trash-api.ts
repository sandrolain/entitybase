import { type ApiOptions, apiGet, apiWrite } from "../request";
import { object, validId, validName } from "./data-api";

const PREFIX = "/api/v1/";
export interface TrashItem {
  id: string;
  record_id: string;
  deleted_at: string;
  expires_at: string;
  title?: string;
}
export interface TrashPage {
  items: TrashItem[];
  next_cursor: string;
}
function base(entity: string) {
  validName(entity);
  return `/api/v1/entities/${encodeURIComponent(entity)}/trash`;
}
export async function listTrash(
  entity: string,
  cursor = "",
  options: ApiOptions = {},
): Promise<TrashPage> {
  const url = `${base(entity)}${cursor ? `?cursor=${encodeURIComponent(cursor)}` : ""}`;
  const value = await apiGet<unknown>(url, PREFIX, options);
  if (
    !object(value) ||
    !Array.isArray(value.items) ||
    typeof value.next_cursor !== "string"
  )
    throw new Error("Invalid trash response");
  const items = value.items.map((item): TrashItem => {
    if (
      !object(item) ||
      typeof item.id !== "string" ||
      typeof item.record_id !== "string" ||
      typeof item.deleted_at !== "string" ||
      typeof item.expires_at !== "string" ||
      (item.title !== undefined && typeof item.title !== "string")
    )
      throw new Error("Invalid trash item response");
    if (
      Number.isNaN(Date.parse(item.deleted_at)) ||
      (item.expires_at !== "" && Number.isNaN(Date.parse(item.expires_at)))
    )
      throw new Error("Invalid trash item response");
    return item as unknown as TrashItem;
  });
  return { items, next_cursor: value.next_cursor };
}
function itemPath(entity: string, id: string) {
  validId(id);
  return `${base(entity)}/${encodeURIComponent(id)}`;
}
export function restoreTrash(
  entity: string,
  id: string,
  options: ApiOptions = {},
) {
  return apiWrite<unknown>(
    `${itemPath(entity, id)}/restore`,
    PREFIX,
    { method: "POST" },
    options,
  );
}
export function permanentlyDeleteTrash(
  entity: string,
  id: string,
  options: ApiOptions = {},
) {
  return apiWrite<void>(
    itemPath(entity, id),
    PREFIX,
    { method: "DELETE" },
    options,
  );
}
