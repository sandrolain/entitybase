import { parseJson } from "./json";
import {
  formatJson,
  isJsonObject,
  type JsonObject,
  type JsonPath,
  renameIn,
  setIn,
} from "./json-document";

export const FIELD_TYPES = [
  "string",
  "integer",
  "number",
  "boolean",
  "object",
  "array",
] as const;
export type FieldType = (typeof FIELD_TYPES)[number];

/** Fields deeper than this cannot be indexed or marked as read-only. */
export const MAX_LEVEL = 4;

const NAME = /^[a-z][a-z0-9_]{0,62}$/;
export const RESERVED_FIELDS = new Set([
  "id",
  "tenant_id",
  "invalid_since",
  "revision",
  "schema_version",
  "created_at",
  "updated_at",
]);
const RESERVED_ENTITIES = new Set(["schema", "system", "admin"]);
const NAME_RULE =
  "Use lowercase letters, digits and underscores, starting with a letter, up to 63 characters";

// These combine with the type in ways that a form cannot show faithfully.
const ADVANCED = [
  "$ref",
  "$dynamicRef",
  "allOf",
  "anyOf",
  "oneOf",
  "not",
  "if",
  "then",
  "else",
];

export type FieldShape =
  { kind: "simple"; type: FieldType; nullable: boolean } | { kind: "advanced" };

export function fieldShape(schema: unknown): FieldShape {
  const advanced = { kind: "advanced" } as const;
  if (
    !isJsonObject(schema) ||
    ADVANCED.some((key) => Object.hasOwn(schema, key))
  )
    return advanced;
  const types = Array.isArray(schema.type) ? schema.type : [schema.type];
  const [type, ...others] = types.filter((item) => item !== "null");
  if (others.length > 0 || !FIELD_TYPES.includes(type as FieldType))
    return advanced;
  return {
    kind: "simple",
    type: type as FieldType,
    nullable: types.includes("null"),
  };
}

export interface Limit {
  key: string;
  label: string;
  value: "count" | "number" | "positive" | "integer" | "text";
}

const count = (key: string, label: string): Limit => ({
  key,
  label,
  value: "count",
});

export function limitsOf(type: FieldType): Limit[] {
  switch (type) {
    case "string":
      return [
        count("minLength", "Minimum length"),
        count("maxLength", "Maximum length"),
        { key: "pattern", label: "Pattern", value: "text" },
        { key: "format", label: "Format", value: "text" },
      ];
    case "integer":
    case "number": {
      const value = type === "integer" ? "integer" : "number";
      return [
        { key: "minimum", label: "Minimum", value },
        { key: "maximum", label: "Maximum", value },
        { key: "exclusiveMinimum", label: "Greater than", value },
        { key: "exclusiveMaximum", label: "Less than", value },
        { key: "multipleOf", label: "Multiple of", value: "positive" },
      ];
    }
    case "array":
      return [
        count("minItems", "Minimum items"),
        count("maxItems", "Maximum items"),
      ];
    default:
      return [];
  }
}

const NUMBER = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;

export function limitError(limit: Limit, text: string): string | null {
  if (text === "") return null;
  switch (limit.value) {
    case "count":
      return /^(?:0|[1-9]\d{0,14})$/.test(text)
        ? null
        : "Enter a whole number, 0 or more";
    case "integer":
      return /^-?(?:0|[1-9]\d*)$/.test(text) ? null : "Enter a whole number";
    case "number":
      return NUMBER.test(text) ? null : "Enter a number";
    case "positive":
      return NUMBER.test(text) && Number(text) > 0
        ? null
        : "Enter a number greater than 0";
    case "text":
      return limit.key === "pattern" ? patternError(text) : null;
  }
}

function patternError(text: string): string | null {
  try {
    new RegExp(text, "u");
    return null;
  } catch {
    return "This is not a valid regular expression";
  }
}

/** Text of a limit, or null when the form cannot show its value. */
export function limitText(schema: JsonObject, limit: Limit): string | null {
  const value = schema[limit.key];
  if (value === undefined) return "";
  if (limit.value === "text") return typeof value === "string" ? value : null;
  // Raw numbers keep the spelling of the definition.
  const text = JSON.stringify(value);
  return NUMBER.test(text) ? text : null;
}

export function setLimit(
  schema: JsonObject,
  limit: Limit,
  text: string,
): JsonObject {
  const value =
    text === "" ? undefined : limit.value === "text" ? text : parseJson(text);
  return setIn(schema, [limit.key], value) as JsonObject;
}

export function hasChoices(type: FieldType): boolean {
  return type === "string" || type === "integer" || type === "number";
}

/** Allowed values, one per line, or null when the form cannot show them. */
export function choicesText(
  schema: JsonObject,
  type: FieldType,
): string | null {
  if (schema.enum === undefined) return "";
  if (!Array.isArray(schema.enum)) return null;
  const lines: string[] = [];
  for (const value of schema.enum) {
    if (value === null) continue;
    if (type === "string") {
      if (typeof value !== "string" || !/^[^\r\n]+$/.test(value)) return null;
      lines.push(value);
    } else {
      const text = JSON.stringify(value);
      if (!NUMBER.test(text)) return null;
      lines.push(text);
    }
  }
  return lines.length > 0 ? lines.join("\n") : null;
}

const choiceLines = (text: string) => text.split("\n").filter(Boolean);

export function choicesError(text: string, type: FieldType): string | null {
  const lines = choiceLines(text);
  if (new Set(lines).size < lines.length) return "Remove the repeated value";
  if (type === "string") return null;
  const rule = type === "integer" ? /^-?(?:0|[1-9]\d*)$/ : NUMBER;
  return lines.every((line) => rule.test(line))
    ? null
    : `Enter one ${type === "integer" ? "whole number" : "number"} per line`;
}

export function setChoices(
  schema: JsonObject,
  type: FieldType,
  nullable: boolean,
  text: string,
): JsonObject {
  const values = choiceLines(text).map((line) =>
    type === "string" ? line : parseJson(line),
  );
  if (values.length === 0)
    return setIn(schema, ["enum"], undefined) as JsonObject;
  // A list of allowed values refuses null unless null is in the list.
  return setIn(
    schema,
    ["enum"],
    [...values, ...(nullable ? [null] : [])],
  ) as JsonObject;
}

export function setNullable(
  schema: JsonObject,
  type: FieldType,
  nullable: boolean,
): JsonObject {
  const next = setIn(
    schema,
    ["type"],
    nullable ? [type, "null"] : type,
  ) as JsonObject;
  if (!Array.isArray(next.enum)) return next;
  const values = next.enum.filter((item) => item !== null);
  return setIn(
    next,
    ["enum"],
    nullable ? [...values, null] : values,
  ) as JsonObject;
}

const TYPE_KEYS: Record<FieldType, string[]> = {
  string: [
    "minLength",
    "maxLength",
    "pattern",
    "format",
    "contentEncoding",
    "contentMediaType",
    "contentSchema",
  ],
  integer: [],
  number: [],
  boolean: [],
  object: [
    "properties",
    "required",
    "additionalProperties",
    "patternProperties",
    "propertyNames",
    "minProperties",
    "maxProperties",
    "dependentRequired",
    "dependentSchemas",
    "unevaluatedProperties",
  ],
  array: [
    "items",
    "prefixItems",
    "contains",
    "minItems",
    "maxItems",
    "uniqueItems",
    "minContains",
    "maxContains",
    "unevaluatedItems",
  ],
};
const NUMBER_KEYS = limitsOf("number").map((limit) => limit.key);
TYPE_KEYS.integer = NUMBER_KEYS;
TYPE_KEYS.number = NUMBER_KEYS;
const VALUE_KEYS = ["enum", "const", "default", "examples"];

/** Changes the type and tells which settings do not apply any more. */
export function changeType(
  schema: JsonObject,
  type: FieldType,
): { schema: JsonObject; removed: string[] } {
  const shape = fieldShape(schema);
  if (shape.kind === "advanced" || shape.type === type)
    return { schema, removed: [] };
  const dropped = new Set([
    ...TYPE_KEYS[shape.type].filter((key) => !TYPE_KEYS[type].includes(key)),
    // Every integer is also a number, so its values stay valid.
    ...(shape.type === "integer" && type === "number" ? [] : VALUE_KEYS),
  ]);
  // A limit such as 1.5 has no place in the form of an integer.
  if (type === "integer")
    for (const limit of limitsOf("integer")) {
      const text = limitText(schema, limit);
      if (text === null || limitError(limit, text)) dropped.add(limit.key);
    }
  const removed = Object.keys(schema).filter((key) => dropped.has(key));
  let next: unknown = schema;
  for (const key of removed) next = setIn(next, [key], undefined);
  next = setIn(next, ["type"], shape.nullable ? [type, "null"] : type);
  if (type === "object") next = setIn(next, ["properties"], {});
  if (type === "array") next = setIn(next, ["items"], { type: "string" });
  return {
    schema: next as JsonObject,
    // The fresh parts of an empty object or list are nothing to warn about.
    removed: removed.filter((key) => {
      const text = JSON.stringify(schema[key]);
      return !(
        (key === "properties" && text === "{}") ||
        (key === "items" && text === '{"type":"string"}')
      );
    }),
  };
}

/** Settings that the form does not show, so that it can mention them. */
export function hiddenSettings(schema: JsonObject): string[] {
  const shape = fieldShape(schema);
  if (shape.kind === "advanced") return [];
  const { type } = shape;
  const shown = new Set(["type", "description", "readOnly"]);
  if (
    schema.description !== undefined &&
    typeof schema.description !== "string"
  )
    shown.delete("description");
  for (const limit of limitsOf(type))
    if (limitText(schema, limit) !== null) shown.add(limit.key);
  if (hasChoices(type) && choicesText(schema, type) !== null) shown.add("enum");
  if (type === "array")
    for (const key of ["items", "uniqueItems"]) shown.add(key);
  if (type === "object" && readFields(schema))
    for (const key of ["properties", "required"]) shown.add(key);
  return Object.keys(schema).filter((key) => !shown.has(key));
}

export interface Field {
  name: string;
  schema: unknown;
  required: boolean;
}

/** The fields of an object schema, or null when the form cannot show them. */
export function readFields(schema: unknown): Field[] | null {
  if (!isJsonObject(schema)) return null;
  const { properties = {}, required = [] } = schema;
  if (
    !isJsonObject(properties) ||
    !Array.isArray(required) ||
    required.some((name) => typeof name !== "string")
  )
    return null;
  return Object.entries(properties).map(([name, field]) => ({
    name,
    schema: field,
    required: required.includes(name),
  }));
}

export function entityNameError(name: string): string | null {
  if (!NAME.test(name)) return NAME_RULE;
  return RESERVED_ENTITIES.has(name) ? "This name is reserved" : null;
}

export function fieldNameError(
  name: string,
  others: string[],
  level: number,
): string | null {
  if (others.includes(name)) return "Another field has this name";
  if (level > 1) return name === "" ? "Enter a name" : null;
  if (!NAME.test(name)) return NAME_RULE;
  return RESERVED_FIELDS.has(name) ? "This name is reserved" : null;
}

/** Read-only works on named fields of objects, and not inside lists. */
export function canBeReadOnly(path: JsonPath): boolean {
  const parts = path.slice(1);
  return (
    parts.length <= MAX_LEVEL * 2 &&
    parts.every((part, index) =>
      index % 2 === 0 ? part === "properties" : NAME.test(String(part)),
    )
  );
}

export function setRequired(
  schema: JsonObject,
  name: string,
  required: boolean,
): JsonObject {
  const names = ((schema.required ?? []) as string[]).filter(
    (item) => item !== name,
  );
  if (required) names.push(name);
  return setIn(
    schema,
    ["required"],
    names.length > 0 ? names : undefined,
  ) as JsonObject;
}

export function renameField(
  schema: JsonObject,
  from: string,
  to: string,
): JsonObject {
  const next = renameIn(schema, ["properties"], from, to) as JsonObject;
  if (!Array.isArray(schema.required)) return next;
  return setIn(
    next,
    ["required"],
    schema.required.map((name) => (name === from ? to : name)),
  ) as JsonObject;
}

export function removeField(schema: JsonObject, name: string): JsonObject {
  const next = setIn(schema, ["properties", name], undefined) as JsonObject;
  return Array.isArray(schema.required) && schema.required.includes(name)
    ? setRequired(next, name, false)
    : next;
}

function freeName(schema: JsonObject, name: (index: number) => string): string {
  const taken = (schema.properties ?? {}) as JsonObject;
  let index = 1;
  while (Object.hasOwn(taken, name(index))) index++;
  return name(index);
}

export function addField(schema: JsonObject): {
  schema: JsonObject;
  name: string;
} {
  const name = freeName(schema, (index) => `field_${index}`);
  return {
    name,
    schema: setIn(schema, ["properties", name], {
      type: "string",
    }) as JsonObject,
  };
}

export function duplicateField(
  schema: JsonObject,
  name: string,
): { schema: JsonObject; name: string } {
  const copy = freeName(
    schema,
    (index) => `${name.slice(0, 54)}_copy${index > 1 ? index : ""}`,
  );
  const properties = schema.properties as JsonObject;
  const next = setIn(
    schema,
    ["properties"],
    Object.fromEntries(
      Object.entries(properties).flatMap((entry) =>
        entry[0] === name ? [entry, [copy, entry[1]]] : [entry],
      ),
    ),
  ) as JsonObject;
  const required = (schema.required ?? []) as string[];
  return {
    name: copy,
    schema: required.includes(name) ? setRequired(next, copy, true) : next,
  };
}

export function moveField(
  schema: JsonObject,
  name: string,
  step: -1 | 1,
): JsonObject {
  const entries = Object.entries(schema.properties as JsonObject);
  const from = entries.findIndex(([item]) => item === name);
  const [entry] = entries.splice(from, 1);
  if (!entry) return schema;
  entries.splice(from + step, 0, entry);
  return setIn(
    schema,
    ["properties"],
    Object.fromEntries(entries),
  ) as JsonObject;
}

/** Where a part starts in the text, or 0 when the text is laid out by hand. */
export function offsetInText(
  text: string,
  value: unknown,
  path: JsonPath,
): number {
  const mark = "\u0001here";
  const marked = formatJson(setIn(value, path, mark));
  const offset = marked.indexOf(JSON.stringify(mark));
  return offset > 0 && text.startsWith(marked.slice(0, offset)) ? offset : 0;
}
