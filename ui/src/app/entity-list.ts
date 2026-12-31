import { type EntityMetadata, object } from "./data-api";

export type FilterOperator =
  | "eq"
  | "ne"
  | "lt"
  | "lte"
  | "gt"
  | "gte"
  | "prefix"
  | "ieq"
  | "iprefix"
  | "contains"
  | "set"
  | "unset";
export const OPERATOR_LABELS: Record<FilterOperator, string> = {
  eq: "is",
  ne: "is not",
  lt: "less than",
  lte: "at most",
  gt: "greater than",
  gte: "at least",
  prefix: "starts with",
  ieq: "is (any case)",
  iprefix: "starts with (any case)",
  contains: "contains",
  set: "has a value",
  unset: "has no value",
};
export interface ListFilter {
  field: string;
  op: FilterOperator;
  value?: unknown;
}

const SCALARS = ["string", "integer", "number", "boolean"];

export function schemaFields(metadata: EntityMetadata) {
  if (!object(metadata.schema) || !object(metadata.schema.properties))
    return [];
  return Object.entries(metadata.schema.properties).flatMap(
    ([name, schema]) => {
      if (!object(schema)) return [];
      const raw = schema.type;
      const type = Array.isArray(raw)
        ? raw.find((item) => item !== "null")
        : raw;
      return typeof type === "string" ? [{ name, type, schema }] : [];
    },
  );
}

export function columnsFor(metadata: EntityMetadata) {
  const fields = schemaFields(metadata);
  const available = new Set(fields.map((field) => field.name));
  const scalar = fields.filter(({ type }) =>
    ["string", "integer", "number", "boolean"].includes(type),
  );
  const columns = metadata.display.columns.length
    ? metadata.display.columns.filter((name) => available.has(name))
    : [
        ...(metadata.display.title && available.has(metadata.display.title)
          ? [metadata.display.title]
          : []),
        ...scalar
          .map(({ name }) => name)
          .filter((name) => name !== metadata.display.title)
          .slice(0, 5),
      ];
  return [...new Set([...columns, "updated_at"])];
}

export interface FilterableField {
  name: string;
  type: string;
  schema: Record<string, unknown>;
  operators: FilterOperator[];
}

/** The server filters and sorts only by the first field of an index. */
function firstFields(metadata: EntityMetadata, fold: boolean) {
  return new Set([
    ...metadata.indexes
      .filter((index) => index.fold === fold)
      .map((index) => index.fields[0] ?? ""),
    ...(fold ? [] : metadata.relations.map((relation) => relation.field)),
  ]);
}

export function filterableFields(metadata: EntityMetadata): FilterableField[] {
  const plain = firstFields(metadata, false);
  const folded = firstFields(metadata, true);
  return schemaFields(metadata).flatMap(({ name, type, schema }) => {
    const usable = metadata.unindexed || plain.has(name);
    const operators: FilterOperator[] = [];
    if (type === "array") {
      const item = object(schema.items) ? schema.items.type : undefined;
      if (usable && SCALARS.includes(String(item))) operators.push("contains");
    } else if (SCALARS.includes(type)) {
      if (usable) {
        operators.push("eq", "ne");
        if (type !== "boolean") operators.push("lt", "lte", "gt", "gte");
        if (type === "string") operators.push("prefix");
        operators.push("set", "unset");
      }
      if (type === "string" && (metadata.unindexed || folded.has(name)))
        operators.push("ieq", "iprefix");
    }
    return operators.length ? [{ name, type, schema, operators }] : [];
  });
}

/** The type of the value to compare with: that of the items for a list. */
export function valueType(field: FilterableField): string {
  return field.type === "array" && object(field.schema.items)
    ? String(field.schema.items.type)
    : field.type;
}

/** A complete condition, because an incomplete one cannot stay in the address. */
export function startFilter(
  field: FilterableField,
  op: FilterOperator = field.operators.includes("set")
    ? "set"
    : (field.operators[0] ?? "eq"),
): ListFilter {
  if (op === "set" || op === "unset") return { field: field.name, op };
  const type = valueType(field);
  return {
    field: field.name,
    op,
    value: type === "boolean" ? true : type === "string" ? "" : 0,
  };
}

export function sortableFields(metadata: EntityMetadata): string[] {
  const plain = firstFields(metadata, false);
  return [
    ...schemaFields(metadata)
      .filter(
        ({ name, type }) =>
          SCALARS.includes(type) && (metadata.unindexed || plain.has(name)),
      )
      .map(({ name }) => name),
    "created_at",
    "updated_at",
  ];
}

export function parseListFilter(
  value: unknown,
  metadata: EntityMetadata,
): ListFilter[] {
  if (!Array.isArray(value)) return [];
  const fields = new Map(
    filterableFields(metadata).map((field) => [field.name, field]),
  );
  return value.flatMap((entry) => {
    if (
      !object(entry) ||
      typeof entry.field !== "string" ||
      !fields.has(entry.field)
    )
      return [];
    const operator = entry.op;
    const field = fields.get(entry.field);
    if (!field?.operators.includes(operator as FilterOperator)) return [];
    if (operator === "set" || operator === "unset")
      return [{ field: entry.field, op: operator } as ListFilter];
    if (!("value" in entry)) return [];
    if (!validFilterValue(valueType(field), entry.value)) return [];
    return [
      {
        field: entry.field,
        op: operator as FilterOperator,
        value: entry.value,
      },
    ];
  });
}

function validFilterValue(type: string, value: unknown) {
  if (type === "string") return typeof value === "string";
  if (type === "boolean") return typeof value === "boolean";
  if (type !== "integer" && type !== "number") return false;
  // Big numbers are raw JSON objects: judge the text, not the JS type.
  const raw = typeof value === "string" ? "" : (JSON.stringify(value) ?? "");
  return type === "integer"
    ? /^-?\d+$/.test(raw)
    : /^-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?$/.test(raw);
}

/** An empty text matches nothing useful, so it does not filter yet. */
function isComplete({ op, value }: ListFilter) {
  return op === "set" || op === "unset" || value !== "";
}

export function filterObject(filters: ListFilter[]) {
  const conditions = filters.filter(isComplete).map(({ field, op, value }) => ({
    field,
    op: op === "set" ? "ne" : op === "unset" ? "eq" : op,
    ...(op === "set"
      ? { value: null }
      : op === "unset"
        ? { value: null }
        : { value }),
  }));
  return conditions.length === 0
    ? undefined
    : conditions.length === 1
      ? conditions[0]
      : { and: conditions };
}

export function displayValue(value: unknown): string {
  if (value === undefined) return "—";
  if (value === null) return "Not set";
  if (typeof value === "boolean") return value ? "Yes" : "No";
  if (typeof value === "string") return value;
  if (typeof value === "number") return String(value);
  if (Array.isArray(value))
    return value.length ? value.map(displayValue).join(", ") : "Empty list";
  if (object(value))
    return Object.keys(value).length ? JSON.stringify(value) : "Empty object";
  return String(value);
}

export function validSort(value: unknown, metadata: EntityMetadata): string {
  if (typeof value !== "string") return "";
  const field = value.startsWith("-") ? value.slice(1) : value;
  return sortableFields(metadata).includes(field) ? value : "";
}
