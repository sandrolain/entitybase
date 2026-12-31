/** Whether numbers keep their exact spelling. Without it, nothing is edited. */
export const keepsNumbers = "rawJSON" in JSON;
export const OLD_BROWSER =
  "This browser is too old to edit records: it could change long numbers. Update it to edit.";

export function parseJson(text: string): unknown {
  type RawJSON = { rawJSON(source: string): unknown };
  type ContextReviver = (
    this: unknown,
    key: string,
    value: unknown,
    context?: { source?: string },
  ) => unknown;
  const rawJSON = (JSON as unknown as Partial<RawJSON>).rawJSON;
  if (!rawJSON) return JSON.parse(text) as unknown;
  return JSON.parse(text, function (this: unknown, _key, value, context) {
    if (typeof value !== "number" || !context?.source) return value;
    const source = context.source;
    if (String(value) !== source) return rawJSON(source);
    return value;
  } as ContextReviver) as unknown;
}
