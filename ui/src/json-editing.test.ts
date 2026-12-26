import { readdirSync, readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { parseJson } from "./json";
import { formatJson, getIn, renameIn, setIn } from "./json-document";
import { findJsonProblem, linePosition } from "./json-problem";
import { historyReducer } from "./text-history";

describe("findJsonProblem", () => {
  it.each([
    ["", 0, "Expected a value"],
    ["{", 1, "closing"],
    ['{"a" 1}', 5, "colon"],
    ['{"a":1 "b":2}', 7, "comma"],
    ['{"a":1,}', 6, "Remove the comma"],
    ["[1,2,]", 4, "Remove the comma"],
    ["{a:1}", 1, "name in double quotes"],
    ['{"a":tru}', 5, "not a JSON value"],
    ["[01]", 2, "comma"],
    ['["a\nb"]', 1, "no closing double quote"],
    ['["\\x"]', 2, "escape"],
    ['{"a":1,"\\u0061":2}', 7, "Repeated name"],
    ["{} x", 3, "after the end"],
    ["[".repeat(5000), 201, "nested"],
  ])("reports %j at %i", (text, offset, message) => {
    const problem = findJsonProblem(text);
    expect(problem?.offset).toBe(offset);
    expect(problem?.message).toContain(message);
  });

  it("agrees with JSON.parse", () => {
    const parts = [
      "{",
      "}",
      "[",
      "]",
      '"a"',
      '"b"',
      ":",
      ",",
      "1",
      "-",
      "null",
    ];
    let seed = 7;
    const random = (size: number) => {
      seed = (seed * 48271) % 2147483647;
      return seed % size;
    };
    let valid = 0;
    for (let round = 0; round < 20000; round++) {
      const text = Array.from(
        { length: 1 + random(7) },
        () => parts[random(parts.length)],
      ).join("");
      let parsed = true;
      try {
        JSON.parse(text);
        valid++;
      } catch {
        parsed = false;
      }
      const problem = findJsonProblem(text);
      if (!problem?.message.startsWith("Repeated"))
        expect([text, problem === null]).toEqual([text, parsed]);
    }
    expect(valid).toBeGreaterThan(100);
  });

  it("converts an offset to a line and a column", () => {
    expect(linePosition("{\n  x", 4)).toEqual({ line: 2, column: 3 });
  });
});

describe("JSON document", () => {
  const source =
    '{"name":"a","x-unknown":{"big":9007199254740993,"d":1.0},"schema":{"properties":{"one":{"type":["string","null"]},"two":{"maximum":1e400}}}}';
  const document = parseJson(source);

  it("keeps the published definitions of the Compose setup unchanged", () => {
    const folder = `${import.meta.dirname}/../../deploy/compose/entities`;
    const files = readdirSync(folder).filter((name) => name.endsWith(".json"));
    expect(files.length).toBeGreaterThan(2);
    for (const file of files) {
      const text = readFileSync(`${folder}/${file}`, "utf8");
      expect(findJsonProblem(text)).toBeNull();
      const compact = JSON.stringify(JSON.parse(text));
      expect(JSON.stringify(parseJson(formatJson(parseJson(text))))).toBe(
        compact,
      );
    }
  });

  it("changes one part and leaves the rest as it was", () => {
    const path = ["schema", "properties", "one", "type"];
    const changed = setIn(document, path, "integer");
    expect(JSON.stringify(changed)).toBe(
      source.replace('["string","null"]', '"integer"'),
    );
    expect(JSON.stringify(document)).toBe(source);
    expect(getIn(changed, ["x-unknown"])).toBe(getIn(document, ["x-unknown"]));
    expect(JSON.stringify(setIn(document, ["name"], undefined))).toBe(
      source.replace('"name":"a",', ""),
    );
    expect(setIn({}, ["indexes"], ["a"])).toEqual({ indexes: ["a"] });
    expect(setIn({ a: [1, 2, 3] }, ["a", 1], undefined)).toEqual({ a: [1, 3] });
    expect(setIn(document, ["missing", "deep"], undefined)).toEqual(document);
    expect(() => setIn(document, ["name", "x"], 1)).toThrow("Cannot change");
    expect(() => setIn(document, ["x-unknown", "big", "rawJSON"], 1)).toThrow(
      "Cannot change",
    );
  });

  it("renames in place and refuses a name already in use", () => {
    const path = ["schema", "properties"];
    expect(JSON.stringify(renameIn(document, path, "one", "first"))).toBe(
      source.replace('"one"', '"first"'),
    );
    expect(() => renameIn(document, path, "one", "two")).toThrow("exists");
    expect(renameIn(document, path, "missing", "x")).toBe(document);
  });

  it("handles a member named __proto__ as data", () => {
    const text = '{"__proto__":{"a":1},"b":2}';
    expect(JSON.stringify(setIn(JSON.parse(text), ["__proto__", "a"], 3))).toBe(
      '{"__proto__":{"a":3},"b":2}',
    );
  });
});

describe("text history", () => {
  const entry = (text: string, base = 1) => ({ text, base, caret: 0 });
  const start = {
    past: [],
    present: entry("a"),
    future: [],
    typedAt: null,
    moves: 0,
  };
  const change = (
    state: Parameters<typeof historyReducer>[0],
    next: ReturnType<typeof entry>,
    typedAt: number | null,
  ) => historyReducer(state, { type: "change", next, typedAt });

  it("groups quick typing and separates pauses and other changes", () => {
    let state = change(start, entry("ab"), 1000);
    state = change(state, entry("abc"), 1500);
    expect(state.past).toHaveLength(1);
    state = change(state, entry("abcd"), 5000);
    state = change(state, entry("pasted"), null);
    expect(state.past.map((item) => item.text)).toEqual(["a", "abc", "abcd"]);
  });

  it("restores the base version together with the text", () => {
    let state = change(start, entry("new", 2), null);
    state = historyReducer(state, { type: "undo" });
    expect(state.present).toEqual(entry("a", 1));
    state = historyReducer(state, { type: "redo" });
    expect(state.present).toEqual(entry("new", 2));
    expect(historyReducer(state, { type: "redo" })).toBe(state);
    state = historyReducer(state, { type: "undo" });
    expect(change(state, entry("other"), null).future).toEqual([]);
  });

  it("keeps a limited number of steps", () => {
    let state = start as Parameters<typeof historyReducer>[0];
    for (let step = 0; step < 150; step++)
      state = change(state, entry(`v${step}`), null);
    expect(state.past).toHaveLength(100);
  });
});
