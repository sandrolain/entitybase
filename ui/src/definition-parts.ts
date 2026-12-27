import { type FieldInfo, isStrings, readIndex } from "./field-references";
import { getIn, isJsonObject, type JsonObject } from "./json-document";

export const MAX_GROUP = 5;
export const MAX_UNIQUE = 10;
export const MAX_SEARCH = 10;

export type Fields = Map<string, FieldInfo>;
type Test = (info: FieldInfo, name: string) => boolean;

const SCALARS = ["string", "number", "integer", "boolean"];
export const isScalar: Test = (info) => info.scalar;
export const isText: Test = (info) => info.kind === "string";
export const isIndexable: Test = (info) =>
  info.scalar || (info.kind === "array" && SCALARS.includes(info.itemsKind));
export const isRelation: Test = (info, name) =>
  !name.includes(".") && relationKind(info) !== null;
/** Lists and objects can have a default too, but only as JSON. */
export const hasSimpleDefault: Test = (info) => SCALARS.includes(info.kind);

export function relationKind(info: FieldInfo | undefined) {
  if (info?.kind === "string") return "one";
  return info?.kind === "array" && info.itemsKind === "string" ? "many" : null;
}

export function namesOf(fields: Fields, test: Test, except: string[] = []) {
  return [...fields]
    .filter(([name, info]) => test(info, name) && !except.includes(name))
    .map(([name]) => name);
}

function fieldProblem(
  names: string[],
  fields: Fields,
  test: Test,
  rule: string,
): string | null {
  for (const [index, name] of names.entries()) {
    const info = fields.get(name);
    if (!info) return `There is no field named ${name}`;
    if (!test(info, name)) return `${name} ${rule}`;
    if (names.indexOf(name) !== index) return `${name} is repeated`;
  }
  return null;
}

const SCALAR_RULE = "must be a text, a number or a boolean";

export function indexProblem(
  entries: unknown[],
  position: number,
  fields: Fields,
): string | null {
  const index = readIndex(entries[position]);
  if (!index) return null;
  const single = index.fields.length === 1;
  if (index.fields.length < 1 || index.fields.length > MAX_GROUP)
    return `Use 1 to ${MAX_GROUP} fields`;
  const same = (entry: unknown) =>
    JSON.stringify(readIndex(entry)) === JSON.stringify(index);
  if (entries.findIndex(same) < position) return "Same as another index";
  if (index.fold)
    return single
      ? fieldProblem(index.fields, fields, isText, "must be a text")
      : "Only an index on one field can ignore upper and lower case";
  return fieldProblem(
    index.fields,
    fields,
    single ? isIndexable : isScalar,
    single ? `${SCALAR_RULE}, or a list of them` : SCALAR_RULE,
  );
}

export function uniqueProblem(
  entries: unknown[],
  position: number,
  fields: Fields,
): string | null {
  const names = entries[position];
  if (!isStrings(names)) return null;
  if (names.length < 1 || names.length > MAX_GROUP)
    return `Use 1 to ${MAX_GROUP} fields`;
  const same = (entry: unknown) =>
    JSON.stringify(entry) === JSON.stringify(names);
  if (entries.findIndex(same) < position) return "Same as another constraint";
  return fieldProblem(names, fields, isScalar, SCALAR_RULE);
}

export function searchProblem(names: string[], fields: Fields): string | null {
  if (names.length > MAX_SEARCH) return `Use at most ${MAX_SEARCH} fields`;
  return fieldProblem(names, fields, isText, "must be a text");
}

export interface Relation {
  entity: string;
  kind: string;
  onDelete: string;
}

/** A relation, or null when the form cannot show it. */
export function readRelation(value: unknown): Relation | null {
  if (!isJsonObject(value)) return null;
  const { entity, kind, onDelete = "restrict", ...others } = value;
  if (
    typeof entity !== "string" ||
    (kind !== "one" && kind !== "many") ||
    (onDelete !== "restrict" && onDelete !== "cascade") ||
    Object.keys(others).length > 0
  )
    return null;
  return { entity, kind, onDelete };
}

export function relationProblem(
  name: string,
  relation: Relation,
  fields: Fields,
  entities: string[] | null,
): string | null {
  const info = fields.get(name);
  if (!info) return `There is no field named ${name}`;
  if (relation.entity === "") return "Choose an entity";
  if (entities && !entities.includes(relation.entity))
    return `${relation.entity} is not a published and active entity`;
  if (relation.kind !== relationKind(info))
    return relation.kind === "one"
      ? `${name} must be a text to hold one record`
      : `${name} must be a list of texts to hold many records`;
  if (relation.kind === "many" && relation.onDelete === "cascade")
    return "Only a relation to one record can delete in cascade";
  return null;
}

export const AUTH_DEFAULTS = ["$auth.sub", "$auth.tenant"];

/** The schema of a field such as "address.city". */
export function fieldSchema(definition: JsonObject, name: string): unknown {
  return getIn(definition, [
    "schema",
    ...name.split(".").flatMap((part) => ["properties", part]),
  ]);
}

/** Texts that a field allows, or null when any text is allowed. */
export function allowedTexts(schema: unknown): string[] | null {
  const values = getIn(schema, ["enum"]);
  return Array.isArray(values)
    ? values.filter((value) => typeof value === "string")
    : null;
}

export function firstDefault(info: FieldInfo, schema: unknown): unknown {
  if (info.kind === "string") return allowedTexts(schema)?.[0] ?? "";
  if (info.kind === "boolean") return false;
  const values = getIn(schema, ["enum"]);
  return Array.isArray(values)
    ? (values.find((value) => value !== null) ?? 0)
    : 0;
}

/** Problems of a default that show without asking the server. */
export function defaultProblem(
  name: string,
  value: unknown,
  definition: JsonObject,
  fields: Fields,
): string | null {
  const info = fields.get(name);
  if (!info) return `There is no field named ${name}`;
  if (typeof value === "string") {
    if (info.kind !== "string") return `${name} is not a text`;
    if (value.startsWith("$auth."))
      return AUTH_DEFAULTS.includes(value)
        ? null
        : "Only $auth.sub and $auth.tenant are available";
    const allowed = allowedTexts(fieldSchema(definition, name));
    return allowed && !allowed.includes(value)
      ? `${name} does not allow this value`
      : null;
  }
  const kind = JSON.stringify(value);
  if (info.kind === "string" && value !== null)
    return `The value must be a text`;
  if (info.kind === "boolean" && !["true", "false", "null"].includes(kind))
    return "The value must be true or false";
  if (info.kind === "integer" && !/^(?:-?\d+|null)$/.test(kind))
    return "The value must be a whole number";
  if (info.kind === "number" && !/^(?:-?\d.*|null)$/.test(kind))
    return "The value must be a number";
  return null;
}
