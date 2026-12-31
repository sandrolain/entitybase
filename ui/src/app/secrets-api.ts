import {
  ApiError,
  type ApiOptions,
  apiGet,
  apiWrite,
  UnreachableError,
} from "../request";
import { object, validId, validName } from "./data-api";

export type SecretMode = "server" | "client";

export interface SecretItem {
  field: string;
  set: boolean;
  mode: SecretMode;
  updated_at?: string;
  stored_mode?: SecretMode;
  recovery?: string;
  recipients?: string[];
}

/** An answer that does not have the shape the API promises. */
export class SecretResponseError extends Error {
  constructor() {
    super("Invalid secret response");
    this.name = "SecretResponseError";
  }
}

const PREFIX = "/api/v1/";

function secretPath(
  entity: string,
  id: string,
  field?: string,
  action = "",
): string {
  validName(entity);
  validId(id);
  const base = `/api/v1/entities/${entity}/${encodeURIComponent(id)}/secrets`;
  if (field === undefined) return base;
  if (field === "") throw new Error("Invalid secret field");
  return `${base}/${encodeURIComponent(field)}${action}`;
}

function isMode(value: unknown): value is SecretMode {
  return value === "server" || value === "client";
}

function isTime(value: unknown): value is string {
  return typeof value === "string" && !Number.isNaN(Date.parse(value));
}

function isReader(value: unknown): value is string {
  // "hpke:…" for a client key, "server:…" for a value sealed by the server.
  return typeof value === "string" && value !== "";
}

function parseItem(value: unknown): SecretItem {
  if (!object(value)) throw new SecretResponseError();
  const { field, set, mode, stored_mode, updated_at, recovery, recipients } =
    value;
  if (
    typeof field !== "string" ||
    field === "" ||
    typeof set !== "boolean" ||
    !isMode(mode)
  )
    throw new SecretResponseError();
  if (!set) {
    if (
      stored_mode !== undefined ||
      updated_at !== undefined ||
      recipients !== undefined
    )
      throw new SecretResponseError();
  } else if (!isMode(stored_mode) || !isTime(updated_at)) {
    throw new SecretResponseError();
  }
  if (recovery !== undefined && typeof recovery !== "string")
    throw new SecretResponseError();
  if (
    recipients !== undefined &&
    (!Array.isArray(recipients) || !recipients.every(isReader))
  )
    throw new SecretResponseError();
  return {
    field,
    set,
    mode,
    ...(set ? { updated_at: updated_at as string } : {}),
    ...(set ? { stored_mode: stored_mode as SecretMode } : {}),
    ...(recovery === undefined ? {} : { recovery }),
    ...(recipients === undefined ? {} : { recipients: [...recipients] }),
  };
}

function parseList(value: unknown): SecretItem[] {
  if (!object(value) || !Array.isArray(value.items))
    throw new SecretResponseError();
  const items = value.items.map(parseItem);
  if (new Set(items.map((item) => item.field)).size !== items.length)
    throw new SecretResponseError();
  return items;
}

function expectNoContent(answer: unknown): void {
  if (answer !== undefined) throw new SecretResponseError();
}

export async function getSecrets(
  entity: string,
  id: string,
  options: ApiOptions = {},
): Promise<SecretItem[]> {
  return parseList(await apiGet(secretPath(entity, id), PREFIX, options));
}

/** Server mode only. The revision guards against a change made by someone else. */
export async function setSecret(
  entity: string,
  id: string,
  field: string,
  revision: number,
  value: string,
  options: ApiOptions = {},
): Promise<void> {
  expectNoContent(
    await apiWrite(
      secretPath(entity, id, field),
      PREFIX,
      { method: "PUT", json: JSON.stringify({ value }), ifMatch: revision },
      options,
    ),
  );
}

export async function removeSecret(
  entity: string,
  id: string,
  field: string,
  revision: number,
  options: ApiOptions = {},
): Promise<void> {
  expectNoContent(
    await apiWrite(
      secretPath(entity, id, field),
      PREFIX,
      { method: "DELETE", ifMatch: revision },
      options,
    ),
  );
}

/** Server mode only: the value comes back once per call and is never cached here. */
export async function revealSecret(
  entity: string,
  id: string,
  field: string,
  options: ApiOptions = {},
): Promise<string> {
  const answer = await apiWrite(
    secretPath(entity, id, field, "/reveal"),
    PREFIX,
    { method: "POST" },
    options,
  );
  if (
    !object(answer) ||
    typeof answer.value !== "string" ||
    Object.keys(answer).length !== 1
  )
    throw new SecretResponseError();
  return answer.value;
}

const statusTexts = new Map<number, string>([
  [401, "Your session has ended. Sign in again."],
  [403, "You do not have permission for this secret."],
  [
    404,
    "The record or this secret was not found. Reload the record and try again.",
  ],
  [409, "The record is not in a state that allows this change."],
  [412, "The record changed after it was loaded. Reload it and try again."],
  [413, "The value is larger than this field allows."],
  [422, "The server did not accept the value. Check it and try again."],
  [503, "The key for this secret is not available right now. Try again later."],
]);

/** Plain text for a failed call. It never repeats a value or the server's wording. */
export function secretErrorText(error: unknown): string {
  if (error instanceof SecretResponseError)
    return "The server sent an answer that could not be read.";
  if (error instanceof ApiError)
    return statusTexts.get(error.status) ?? "The request failed. Try again.";
  if (error instanceof UnreachableError) return error.message;
  return "The request could not be completed. Check your connection and try again.";
}
