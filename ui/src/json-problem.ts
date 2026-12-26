export interface JsonProblem {
  message: string;
  offset: number;
}

const SPACE = /[ \t\n\r]*/y;
const ESCAPE = /\\(?:["\\/bfnrt]|u[0-9a-fA-F]{4})/y;
const NUMBER = /-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/y;
const LITERAL = /(?:true|false|null)\b/y;
// The server accepts 32 levels; the limit only keeps the recursion safe.
const MAX_DEPTH = 200;

class Stop extends Error {
  readonly offset: number;
  constructor(message: string, offset: number) {
    super(message);
    this.offset = offset;
  }
}

/**
 * Finds the first error in a JSON text. JSON.parse reports positions in a
 * different way in each browser, and silently drops repeated names.
 */
export function findJsonProblem(text: string): JsonProblem | null {
  let at = 0;
  const take = (pattern: RegExp): string | null => {
    pattern.lastIndex = at;
    const match = pattern.exec(text)?.[0] ?? null;
    if (match !== null) at += match.length;
    return match;
  };
  const fail = (message: string, offset = at): never => {
    throw new Stop(message, offset);
  };
  const string = (): string => {
    const start = at++;
    while (at < text.length) {
      const code = text.charCodeAt(at);
      if (code === 0x22) return text.slice(start, ++at);
      if (code < 0x20) break;
      if (code !== 0x5c) at++;
      else if (take(ESCAPE) === null)
        fail("Invalid escape after the backslash");
    }
    return fail("This text has no closing double quote", start);
  };

  // Reads the items after the opening bracket, up to the closing one.
  const items = (close: "}" | "]", item: () => void) => {
    at++;
    take(SPACE);
    if (text[at] === close) {
      at++;
      return;
    }
    for (;;) {
      if (at >= text.length) fail(`The text ends before the closing ${close}`);
      item();
      take(SPACE);
      if (text[at] === close) {
        at++;
        return;
      }
      if (text[at] !== ",")
        fail(
          at >= text.length
            ? `The text ends before the closing ${close}`
            : `Expected a comma or ${close}`,
        );
      const comma = at++;
      take(SPACE);
      if (text[at] === close) fail(`Remove the comma before ${close}`, comma);
    }
  };

  const value = (depth: number) => {
    take(SPACE);
    if (depth > MAX_DEPTH) fail("Too many nested levels");
    if (text[at] === "{") {
      const names = new Set<string>();
      items("}", () => {
        const start = at;
        if (text[at] !== '"') fail("Expected a name in double quotes");
        const name = JSON.parse(string()) as string;
        if (names.has(name)) fail(`Repeated name "${name}"`, start);
        names.add(name);
        take(SPACE);
        if (text[at] !== ":") fail("Expected a colon after the name");
        at++;
        value(depth + 1);
      });
    } else if (text[at] === "[") items("]", () => value(depth + 1));
    else if (text[at] === '"') string();
    else if (take(NUMBER) === null && take(LITERAL) === null)
      fail(at >= text.length ? "Expected a value" : "This is not a JSON value");
  };

  try {
    value(0);
    take(SPACE);
    if (at < text.length) fail("Unexpected text after the end");
    return null;
  } catch (error) {
    if (error instanceof Stop)
      return { message: error.message, offset: error.offset };
    throw error;
  }
}

export function linePosition(text: string, offset: number) {
  const before = text.slice(0, offset).split("\n");
  return { line: before.length, column: (before.at(-1)?.length ?? 0) + 1 };
}
