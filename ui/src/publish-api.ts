import {
  ApiError,
  type ApiOptions,
  apiGetEntity,
  apiWrite,
  isEntityName,
} from "./api";
import { parseJson } from "./json";
import { formatJson, isJsonObject } from "./json-document";

export interface Violation {
  path: string;
  message: string;
}

export interface TestFailure {
  test: string;
  operation: string;
  expected: boolean;
  got: boolean;
}

/** What a check or a refused publication says about the definition. */
export interface Findings {
  errors: Violation[];
  failures: TestFailure[];
  count: number;
  examples: { id: string; errors: Violation[] }[];
  duplicates: { fields: string[]; ids: string[] }[];
  hiddenDuplicates: boolean;
  /** Stored values that the publication deletes for good. */
  removedSecrets: { field: string; count: number }[];
  /** Stored client values that lack the proposed recovery recipient. */
  secretRecovery: { field: string; count: number }[];
  /** Records that hold a secret field in their readable data. */
  secretData: Pick<Findings, "count" | "examples">;
}

const isViolation = (value: unknown): value is Violation =>
  isJsonObject(value) &&
  typeof value.path === "string" &&
  typeof value.message === "string";
const isTexts = (value: unknown): value is string[] =>
  Array.isArray(value) && value.every((item) => typeof item === "string");
const isExample = (value: unknown): value is Findings["examples"][number] =>
  isJsonObject(value) &&
  typeof value.id === "string" &&
  Array.isArray(value.errors) &&
  value.errors.every(isViolation);
const isDuplicate = (value: unknown): value is Findings["duplicates"][number] =>
  isJsonObject(value) && isTexts(value.fields) && isTexts(value.ids);
const isCount = (value: unknown): value is number =>
  Number.isSafeInteger(value) && (value as number) >= 0;
const isRemoved = (
  value: unknown,
): value is Findings["removedSecrets"][number] =>
  isJsonObject(value) &&
  typeof value.field === "string" &&
  isCount(value.count);
const isSecretData = (value: unknown): value is Findings["secretData"] =>
  isJsonObject(value) &&
  isCount(value.count) &&
  Array.isArray(value.examples) &&
  value.examples.every(isExample);
const isSecretRecovery = (
  value: unknown,
): value is Findings["secretRecovery"][number] =>
  isJsonObject(value) &&
  typeof value.field === "string" &&
  isCount(value.count);
const isFailure = (value: unknown): value is TestFailure =>
  isJsonObject(value) &&
  typeof value.test === "string" &&
  typeof value.operation === "string" &&
  typeof value.expected === "boolean" &&
  typeof value.got === "boolean";

/** Returns null when a part does not have the expected form. */
export function readFindings(value: unknown): Findings | null {
  if (!isJsonObject(value)) return null;
  const {
    errors = [],
    failures = [],
    count = 0,
    examples = [],
    duplicates = [],
    hidden_duplicates: hiddenDuplicates = false,
    // A refused publication calls them "secrets".
    secrets = [],
    removed_secrets: removedSecrets = secrets,
    secret_recovery: secretRecovery = [],
    secret_data: secretData = { count: 0, examples: [] },
  } = value;
  if (
    !Array.isArray(errors) ||
    !errors.every(isViolation) ||
    !Array.isArray(failures) ||
    !failures.every(isFailure) ||
    !isCount(count) ||
    !Array.isArray(examples) ||
    !examples.every(isExample) ||
    !Array.isArray(duplicates) ||
    !duplicates.every(isDuplicate) ||
    typeof hiddenDuplicates !== "boolean" ||
    !Array.isArray(removedSecrets) ||
    !removedSecrets.every(isRemoved) ||
    !Array.isArray(secretRecovery) ||
    !secretRecovery.every(isSecretRecovery) ||
    !isSecretData(secretData)
  )
    return null;
  return {
    errors,
    failures,
    count,
    examples,
    duplicates,
    hiddenDuplicates,
    removedSecrets,
    secretRecovery,
    secretData,
  };
}

function entityPath(name: string): string {
  if (!isEntityName(name)) throw new Error("Invalid entity name");
  return `/_admin/v1/entities/${name}`;
}

/** True when the server publishes only with `force`. */
export const needsForce = (findings: Findings) =>
  findings.count > 0 ||
  findings.removedSecrets.length > 0 ||
  findings.secretRecovery.length > 0;

/** Runs the checks of a publication without publishing. */
export async function apiCheck(
  { name, text, base }: Pick<Publication, "name" | "text" | "base">,
  options: ApiOptions = {},
): Promise<Findings> {
  const answer = await apiWrite<unknown>(
    `${entityPath(name)}/validate`,
    { method: "POST", json: compact(text), ifMatch: base || undefined },
    options,
  );
  const findings =
    isJsonObject(answer) && typeof answer.count === "number"
      ? readFindings(answer)
      : null;
  // A misread answer must never look like a check without problems.
  if (!findings) throw new Error("Invalid check response");
  return findings;
}

export interface Publication {
  name: string;
  text: string;
  /** The version that the text replaces; 0 for a new entity. */
  base: number;
  force: boolean;
}

export async function apiPublish(
  { name, text, base, force }: Publication,
  options: ApiOptions = {},
): Promise<number> {
  const path = entityPath(name);
  const json = compact(text);
  const answer = await apiWrite<{ version?: unknown } | null>(
    base === 0 ? "/_admin/v1/entities" : path + (force ? "?force=true" : ""),
    base === 0
      ? { method: "POST", json }
      : { method: "PUT", json, ifMatch: base },
    options,
  );
  const version = answer?.version;
  if (!Number.isSafeInteger(version))
    throw new Error("Invalid publication response");
  return version as number;
}

export interface Published {
  text: string;
  version: number;
}

/** The current definition as the editor shows it; null when there is none. */
export async function apiGetPublished(
  name: string,
  options: ApiOptions = {},
): Promise<Published | null> {
  try {
    const entity = await apiGetEntity(name, options);
    return { text: formatJson(entity.definition), version: entity.version };
  } catch (error) {
    if (error instanceof ApiError && error.status === 404) return null;
    throw error;
  }
}

/** Two texts are the same definition when only their layout differs. */
export const layout = (text: string) => formatJson(parseJson(text));

/** The text to send: spaces would count towards the size limit of the server. */
export const compact = (text: string) => JSON.stringify(parseJson(text));

/** True when the answer proves that the server changed nothing. */
export function isRefusal(error: unknown): error is ApiError {
  return error instanceof ApiError && error.status < 500;
}
