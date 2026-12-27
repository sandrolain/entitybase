import { canBeReadOnly, RESERVED_FIELDS } from "./field-model";
import {
  getIn,
  isJsonObject,
  type JsonObject,
  type JsonPath,
  renameIn,
  setIn,
} from "./json-document";

const NAME = /^[a-z][a-z0-9_]{0,62}$/;
const SCALARS = ["string", "number", "integer", "boolean"];
const MAX_DEPTH = 4;

export interface FieldInfo {
  kind: string;
  itemsKind: string;
  /** Usable in unique constraints and compound indexes. */
  scalar: boolean;
}

const jsonKind = (value: unknown): string =>
  typeof value === "string" || typeof value === "boolean"
    ? typeof value
    : value === null
      ? "null"
      : /^[-\d]/.test(JSON.stringify(value) ?? "")
        ? "number"
        : "other";

function kindOf(schema: unknown): FieldInfo {
  const none = { kind: "", itemsKind: "", scalar: false };
  if (!isJsonObject(schema)) return none;
  const types = [schema.type].flat().filter((type) => type !== "null");
  const values = Array.isArray(schema.enum)
    ? [...new Set(schema.enum.map(jsonKind))].filter((kind) => kind !== "null")
    : [];
  const fromEnum = values.length === 1 ? (values[0] ?? "") : "";
  const kind =
    types[0] === undefined
      ? fromEnum
      : types.length === 1
        ? typeof types[0] === "string"
          ? types[0]
          : ""
        : "";
  const agrees =
    values.length === 0 ||
    fromEnum === kind ||
    (kind === "integer" && fromEnum === "number");
  return {
    kind,
    itemsKind: kind === "array" ? kindOf(schema.items).kind : "",
    scalar: SCALARS.includes(kind) && agrees,
  };
}

/** Fields that other parts can name, such as "title" and "address.city". */
export function collectFields(schema: unknown): Map<string, FieldInfo> {
  const fields = new Map<string, FieldInfo>();
  const walk = (parent: unknown, prefix: string, depth: number) => {
    const properties = getIn(parent, ["properties"]);
    if (depth > MAX_DEPTH || !isJsonObject(properties)) return;
    for (const [name, schema] of Object.entries(properties)) {
      if (!NAME.test(name)) continue;
      const info = kindOf(schema);
      fields.set(prefix + name, info);
      if (info.kind === "object") walk(schema, `${prefix}${name}.`, depth + 1);
    }
  };
  walk(schema, "", 1);
  return fields;
}

/** The name that other parts use for a field, or null when they cannot. */
export function fieldPathOf(path: JsonPath): string | null {
  return path[0] === "schema" && path.length > 1 && canBeReadOnly(path)
    ? path.filter((_, index) => index > 0 && index % 2 === 0).join(".")
    : null;
}

export interface Reference {
  /** The entity that has the field, or null for the definition itself. */
  entity: string | null;
  field: string;
  where: string;
  path: JsonPath;
  /** Kept up to date by the editor when a field is renamed or deleted. */
  linked: boolean;
  /** False when a test record names a field that its entity lacks. */
  known?: boolean;
}

/** The field names of one index, or null when its form is not known. */
export function readIndex(
  entry: unknown,
): { fields: string[]; fold: boolean } | null {
  if (typeof entry === "string") return { fields: [entry], fold: false };
  if (isStrings(entry)) return { fields: entry, fold: false };
  if (
    isJsonObject(entry) &&
    isStrings(entry.fields) &&
    [undefined, true, false].includes(entry.fold as boolean | undefined) &&
    Object.keys(entry).every((key) => key === "fields" || key === "fold")
  )
    return { fields: entry.fields, fold: entry.fold === true };
  return null;
}

export function writeIndex(index: { fields: string[]; fold: boolean }) {
  if (index.fold) return { fields: index.fields, fold: true };
  return index.fields.length === 1 ? index.fields[0] : index.fields;
}

export function isStrings(value: unknown): value is string[] {
  return (
    Array.isArray(value) && value.every((item) => typeof item === "string")
  );
}

const list = (value: unknown): unknown[] => (Array.isArray(value) ? value : []);
const members = (value: unknown): [string, unknown][] =>
  isJsonObject(value) ? Object.entries(value) : [];

// Strings and numbers come first, so that their content is not taken as names.
const RULE_WORDS = /"(?:\\.|[^"\\])*"|[-\d][-+.\deE]*|[\w$.-]+/g;
const RULE_CONSTANTS = new Set(["true", "false", "null", "contains"]);

export function collectReferences(
  definition: JsonObject,
  lookup: (entity: string) => unknown = () => undefined,
): Reference[] {
  const found: Reference[] = [];
  const own = (field: string, where: string, path: JsonPath, linked = false) =>
    found.push({ entity: null, field, where, path, linked });

  list(definition.indexes).forEach((entry, index) => {
    const fields = readIndex(entry)?.fields ?? [];
    const where = `index on ${fields.join(" + ")}`;
    for (const field of fields) own(field, where, ["indexes", index], true);
  });
  list(definition.unique).forEach((entry, index) => {
    if (!isStrings(entry)) return;
    const where = `unique ${entry.join(" + ")}`;
    for (const field of entry) own(field, where, ["unique", index], true);
  });
  list(definition.search).forEach((field, index) => {
    if (typeof field === "string")
      own(field, "text search", ["search", index], true);
  });
  for (const [field] of members(definition.defaults))
    own(field, "default value", ["defaults", field], true);
  const relations = new Map<string, string>();
  for (const [field, relation] of members(definition.relations)) {
    own(field, "relation", ["relations", field], true);
    const entity = getIn(relation, ["entity"]);
    if (typeof entity === "string") relations.set(field, entity);
  }

  const rule = (text: unknown, where: string, path: JsonPath) => {
    if (typeof text !== "string" || text === "public") return;
    for (const [word] of text.matchAll(RULE_WORDS)) {
      if (
        !/^[a-z$_]/i.test(word) ||
        RULE_CONSTANTS.has(word) ||
        word.startsWith("$auth.")
      )
        continue;
      const name = word.replace(/^\$old\./, "");
      const [first = "", second, ...rest] = name.split(".");
      const entity = relations.get(first);
      if (entity === undefined || second === undefined || rest.length > 0) {
        own(name, where, path);
        continue;
      }
      own(first, where, path);
      found.push({ entity, field: second, where, path, linked: false });
    }
  };
  for (const [operation, text] of members(definition.rules))
    rule(text, `${operation} rule`, ["rules", operation]);
  list(definition.webhooks).forEach((webhook, index) => {
    const name = getIn(webhook, ["name"]);
    const where = `webhook ${typeof name === "string" ? name : index + 1}`;
    const path = ["webhooks", index, "schedule"];
    const field = getIn(webhook, ["schedule", "field"]);
    if (typeof field === "string") own(field, where, [...path, "field"]);
    rule(getIn(webhook, ["schedule", "filter"]), where, [...path, "filter"]);
  });

  list(definition.tests).forEach((test, index) => {
    const name = getIn(test, ["name"]);
    const where = `test ${typeof name === "string" ? `"${name}"` : index + 1}`;
    const record = (path: JsonPath, entity: string | null) => {
      const owner = entity === null ? definition : lookup(entity);
      const files = getIn(owner, ["files"]);
      const walk = (value: unknown, schema: unknown, prefix: string) => {
        for (const [key, item] of members(value)) {
          if (
            prefix === "" &&
            (RESERVED_FIELDS.has(key) ||
              (isJsonObject(files) && Object.hasOwn(files, key)))
          )
            continue;
          const child = getIn(schema, ["properties", key]);
          const known = child !== undefined || !isClosed(schema);
          const field = prefix + key;
          found.push({ entity, field, where, path, linked: false, known });
          if (child !== undefined) walk(item, child, `${field}.`);
        }
      };
      walk(getIn(definition, path), getIn(owner, ["schema"]), "");
    };
    record(["tests", index, "record"], null);
    record(["tests", index, "changes"], null);
    for (const [field] of members(getIn(test, ["related"]))) {
      const path = ["tests", index, "related", field];
      own(field, where, path);
      const entity = relations.get(field);
      if (entity !== undefined) record(path, entity);
    }
  });
  return found;
}

/** Whether a name missing from the properties is surely a mistake. */
function isClosed(schema: unknown): boolean {
  return (
    isJsonObject(schema) &&
    [schema.type].flat().includes("object") &&
    isJsonObject(schema.properties) &&
    [undefined, false].includes(
      schema.additionalProperties as boolean | undefined,
    ) &&
    schema.patternProperties === undefined
  );
}

export interface OtherEntity {
  name: string;
  definition: unknown;
}

/** References of this definition, then those of other entities to it. */
function allReferences(
  definition: JsonObject,
  others: OtherEntity[],
): Reference[] {
  const { name } = definition;
  const published = new Map(others.map((item) => [item.name, item.definition]));
  const lookup = (entity: string) =>
    entity === name ? definition : published.get(entity);
  return [
    ...collectReferences(definition, lookup).map((item) =>
      item.entity === name ? { ...item, entity: null } : item,
    ),
    ...others.flatMap((other) =>
      other.name === name || !isJsonObject(other.definition)
        ? []
        : collectReferences(other.definition, lookup)
            .filter((item) => item.entity === name)
            .map((item) => ({
              ...item,
              entity: null,
              where: `entity ${other.name}, ${item.where}`,
              path: [],
            })),
    ),
  ];
}

const once = (references: Reference[]) => [
  ...new Map(
    references.map((item) => [`${item.where}\n${item.field}`, item]),
  ).values(),
];

/** References to fields that do not exist. */
export function brokenReferences(
  definition: JsonObject,
  others: OtherEntity[],
): Reference[] {
  const fields = collectFields(definition.schema);
  const targets = new Map(
    others.map((item) => [
      item.name,
      collectFields(getIn(item.definition, ["schema"])),
    ]),
  );
  return once(
    allReferences(definition, others).filter((item) => {
      if (item.known !== undefined) return !item.known;
      const known = item.entity === null ? fields : targets.get(item.entity);
      return known !== undefined && !known.has(item.field);
    }),
  );
}

const isWithin = (field: string, parent: string) =>
  field === parent || field.startsWith(`${parent}.`);

/** Every place that uses a field or a part of it. */
export function usesOf(
  definition: JsonObject,
  others: OtherEntity[],
  field: string,
): Reference[] {
  return once(
    allReferences(definition, others).filter(
      (item) => item.entity === null && isWithin(item.field, field),
    ),
  );
}

/** Follows a renamed field in the parts that the editor keeps up to date. */
export function renameReferences(
  definition: JsonObject,
  from: string,
  to: string,
): JsonObject {
  const rename = (field: string) =>
    isWithin(field, from) ? to + field.slice(from.length) : field;
  let next: unknown = definition;
  for (const { path, field, linked } of collectReferences(definition)) {
    if (!linked || rename(field) === field) continue;
    const [part = "", key = ""] = path;
    if (part === "defaults" || part === "relations") {
      // A leftover entry with the new name stays, and the old one is reported.
      if (getIn(next, [part, rename(field)]) === undefined)
        next = renameIn(next, [part], String(key), rename(field));
      continue;
    }
    const entry = getIn(next, path);
    if (typeof entry === "string") next = setIn(next, path, rename(entry));
    else if (isStrings(entry)) next = setIn(next, path, entry.map(rename));
    else if (isJsonObject(entry) && isStrings(entry.fields))
      next = setIn(next, [...path, "fields"], entry.fields.map(rename));
  }
  return next as JsonObject;
}

/** Removes the entries that use a deleted field. */
export function removeReferences(
  definition: JsonObject,
  field: string,
): JsonObject {
  const paths = collectReferences(definition)
    .filter((item) => item.linked && isWithin(item.field, field))
    .map((item) => item.path);
  const unique = [
    ...new Map(paths.map((path) => [JSON.stringify(path), path])).values(),
  ];
  let next: unknown = definition;
  // From the last one, because removing an entry moves those after it.
  for (const path of unique.reverse()) next = setIn(next, path, undefined);
  for (const [part] of unique) {
    const value = getIn(next, [String(part)]);
    if (value !== undefined && ["[]", "{}"].includes(JSON.stringify(value)))
      next = setIn(next, [String(part)], undefined);
  }
  return next as JsonObject;
}
