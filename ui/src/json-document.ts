export type JsonObject = Record<string, unknown>;
export type JsonPath = readonly (string | number)[];

const isRawJson = (JSON as { isRawJSON?: (value: unknown) => boolean })
  .isRawJSON;

/** False for the raw numbers of parseJson, which must never be copied. */
export function isJsonObject(value: unknown): value is JsonObject {
  return (
    typeof value === "object" &&
    value !== null &&
    !Array.isArray(value) &&
    !isRawJson?.(value)
  );
}

export function getIn(value: unknown, path: JsonPath): unknown {
  let current = value;
  for (const key of path) {
    if (typeof key === "number" && Array.isArray(current))
      current = current[key];
    else if (isJsonObject(current) && Object.hasOwn(current, key))
      current = current[key];
    else return undefined;
  }
  return current;
}

/**
 * Returns a copy with one part replaced, or removed when next is undefined.
 * Everything outside the path keeps its identity, order and spelling.
 */
export function setIn(value: unknown, path: JsonPath, next: unknown): unknown {
  const [key, ...rest] = path;
  if (key === undefined) return next;
  if (Array.isArray(value) && typeof key === "number") {
    const copy = [...value];
    if (rest.length === 0 && next === undefined) copy.splice(key, 1);
    else copy[key] = setIn(value[key], rest, next);
    return copy;
  }
  if (value !== undefined && !isJsonObject(value))
    throw new Error(`Cannot change "${key}" here`);
  const name = String(key);
  const entries = Object.entries(value ?? {});
  const index = entries.findIndex(([item]) => item === name);
  if (index < 0 && next === undefined) return value;
  const changed = setIn(
    index < 0 ? undefined : entries[index]?.[1],
    rest,
    next,
  );
  if (index < 0) entries.push([name, changed]);
  else if (changed === undefined) entries.splice(index, 1);
  else entries[index] = [name, changed];
  // Unlike an assignment, this also keeps a member named "__proto__".
  return Object.fromEntries(entries);
}

/** Renames a member in place, so that it keeps its position. */
export function renameIn(
  value: unknown,
  path: JsonPath,
  from: string,
  to: string,
): unknown {
  const target = getIn(value, path);
  if (!isJsonObject(target) || !Object.hasOwn(target, from) || from === to)
    return value;
  if (Object.hasOwn(target, to)) throw new Error(`"${to}" already exists`);
  return setIn(
    value,
    path,
    Object.fromEntries(
      Object.entries(target).map(([name, item]) => [
        name === from ? to : name,
        item,
      ]),
    ),
  );
}

export function formatJson(value: unknown): string {
  return JSON.stringify(value, null, 2);
}
