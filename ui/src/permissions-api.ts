import { type ApiOptions, apiGet, apiWrite, isEntityName } from "./api";
import { isJsonObject, setIn } from "./json-document";

export const OPERATIONS = [
  "read",
  "create",
  "update",
  "delete",
  "restore",
  "reveal",
] as const;
export type Operation = (typeof OPERATIONS)[number];
export type RuleKind = "none" | "public" | "roles" | "complex";
export interface PermissionRule {
  operation: Operation;
  kind: RuleKind;
  roles: string[];
  rule?: string;
  inherited_from?: Operation;
}
export interface Permissions {
  version: number;
  operations: PermissionRule[];
  known_roles: string[];
}
export interface AccessResult {
  operation: Operation;
  result: "yes" | "no" | "depends";
  depends_on: string[];
}

export const unknownRoles = (roles: string[], known: string[]) =>
  roles.filter((role) => !known.includes(role));

const isStringList = (v: unknown): v is string[] =>
  Array.isArray(v) && v.every((x) => typeof x === "string");
const isOperation = (v: unknown): v is Operation =>
  OPERATIONS.includes(v as Operation);
export function parsePermissions(value: unknown): Permissions {
  if (
    !isJsonObject(value) ||
    !Number.isSafeInteger(value.version) ||
    (value.version as number) < 1 ||
    !Array.isArray(value.operations) ||
    !isStringList(value.known_roles)
  )
    throw new Error("Invalid permissions response");
  const operations = value.operations.map((item): PermissionRule => {
    // The server leaves out an empty list.
    const roles = isJsonObject(item) ? (item.roles ?? []) : [];
    if (
      !isJsonObject(item) ||
      !isOperation(item.operation) ||
      !["none", "public", "roles", "complex"].includes(String(item.kind)) ||
      !isStringList(roles) ||
      (item.rule !== undefined && typeof item.rule !== "string") ||
      (item.inherited_from !== undefined && !isOperation(item.inherited_from))
    )
      throw new Error("Invalid permissions response");
    if (
      (item.kind === "roles" && roles.length === 0) ||
      (item.kind !== "roles" && roles.length !== 0) ||
      (item.kind === "complex" && typeof item.rule !== "string") ||
      (item.inherited_from !== undefined &&
        (item.operation !== "restore" || item.inherited_from !== "delete"))
    )
      throw new Error("Invalid permissions response");
    return {
      operation: item.operation,
      kind: item.kind as RuleKind,
      roles,
      ...(item.rule === undefined ? {} : { rule: item.rule }),
      ...(item.inherited_from === undefined
        ? {}
        : { inherited_from: item.inherited_from as Operation }),
    };
  });
  if (new Set(operations.map((x) => x.operation)).size !== operations.length)
    throw new Error("Invalid permissions response");
  return {
    version: value.version as number,
    operations,
    known_roles: value.known_roles,
  };
}
export function parseAccessResults(value: unknown): AccessResult[] {
  if (!isJsonObject(value) || !Array.isArray(value.operations))
    throw new Error("Invalid access test response");
  return value.operations.map((item) => {
    const dependsOn = isJsonObject(item) ? (item.depends_on ?? []) : [];
    if (
      !isJsonObject(item) ||
      !isOperation(item.operation) ||
      !["yes", "no", "depends"].includes(String(item.result)) ||
      !isStringList(dependsOn)
    )
      throw new Error("Invalid access test response");
    if (
      dependsOn.some(
        (dependency) => !["record", "subject", "tenant"].includes(dependency),
      )
    )
      throw new Error("Invalid access test response");
    return {
      operation: item.operation,
      result: item.result as AccessResult["result"],
      depends_on: dependsOn,
    };
  });
}
function path(name: string) {
  if (!isEntityName(name)) throw new Error("Invalid entity name");
  return `/_admin/v1/entities/${name}/permissions`;
}
export async function apiGetPermissions(
  name: string,
  options: ApiOptions = {},
) {
  return parsePermissions(await apiGet(path(name), options));
}
export async function apiTestAccess(
  name: string,
  roles: string[],
  options: ApiOptions = {},
) {
  return parseAccessResults(
    await apiWrite(
      `${path(name)}/test`,
      { method: "POST", json: JSON.stringify({ roles }) },
      options,
    ),
  );
}
export function roleRule(roles: string[]) {
  if (!roles.length) return undefined;
  if (roles.length > 30)
    throw new Error("A group rule cannot contain more than 30 groups");
  if (roles.some((role) => !role || hasUnpairedSurrogate(role)))
    throw new Error("A group name cannot be represented in a rule");
  const rule = roles
    .map((role) => `$auth.roles contains ${JSON.stringify(role)}`)
    .join(" || ");
  if (new TextEncoder().encode(rule).length > 2048)
    throw new Error("The group names are too long for a rule");
  return rule;
}

function hasUnpairedSurrogate(value: string) {
  for (let index = 0; index < value.length; index++) {
    const code = value.charCodeAt(index);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = value.charCodeAt(index + 1);
      if (next < 0xdc00 || next > 0xdfff || Number.isNaN(next)) return true;
      index++;
    } else if (code >= 0xdc00 && code <= 0xdfff) return true;
  }
  return false;
}
export function updateDefinitionRules(
  definition: unknown,
  changes: Partial<
    Record<Operation, { kind: Exclude<RuleKind, "complex">; roles: string[] }>
  >,
): unknown {
  if (!isJsonObject(definition)) throw new Error("Invalid definition");
  let rules = definition.rules;
  for (const [operation, change] of Object.entries(changes) as [
    Operation,
    { kind: Exclude<RuleKind, "complex">; roles: string[] },
  ][]) {
    if (change.kind === "roles" && change.roles.length === 0)
      throw new Error("Choose at least one group");
    const rule =
      change.kind === "none"
        ? undefined
        : change.kind === "public"
          ? "public"
          : roleRule(change.roles);
    rules = setIn(rules, [operation], rule);
  }
  return setIn(definition, ["rules"], rules);
}
