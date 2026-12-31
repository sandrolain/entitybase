import { describe, expect, it } from "vitest";
import { diffRecord, mergeConflict } from "./record-patch";

describe("record patches", () => {
  it("diffs additions, removals, replacements, lists, and nested simple values", () => {
    expect(
      diffRecord(
        {
          text: "old",
          count: 2,
          flag: false,
          tags: ["a"],
          nested: { city: "Rome" },
          gone: true,
        },
        {
          text: "new",
          count: 3,
          flag: true,
          tags: ["b", "c"],
          nested: { city: "Milan", zip: "1" },
          added: "yes",
        },
      ),
    ).toEqual([
      { op: "replace", path: "/text", value: "new" },
      { op: "replace", path: "/count", value: 3 },
      { op: "replace", path: "/flag", value: true },
      { op: "replace", path: "/tags", value: ["b", "c"] },
      { op: "replace", path: "/nested/city", value: "Milan" },
      { op: "add", path: "/nested/zip", value: "1" },
      { op: "remove", path: "/gone" },
      { op: "add", path: "/added", value: "yes" },
    ]);
  });
  it("escapes pointer segments and keeps untouched members out of operations", () => {
    expect(
      diffRecord(
        { "a/b~c": "same", hidden: { keep: true } },
        { "a/b~c": "changed", hidden: { keep: true } },
      ),
    ).toEqual([{ op: "replace", path: "/a~1b~0c", value: "changed" }]);
  });
  it("merges one-sided changes and reports conflicting changes", () => {
    expect(
      mergeConflict(
        { a: "x", b: "x" },
        { a: "theirs", b: "x" },
        { a: "yours", b: "mine" },
      ),
    ).toEqual({ merged: { a: "theirs", b: "mine" }, conflicts: ["/a"] });
  });
  it("preserves raw JSON number spelling when creating a patch", () => {
    const raw = (JSON as unknown as { rawJSON?: (value: string) => unknown })
      .rawJSON;
    if (!raw) return;
    const value = raw("9007199254740994");
    const operations = diffRecord(
      { big: raw("9007199254740993") },
      { big: value },
    );
    expect(operations).toHaveLength(1);
    expect(operations[0]?.path).toBe("/big");
    expect(JSON.stringify(operations)).toContain("9007199254740994");
    const nested = diffRecord(
      { details: { big: raw("9007199254740993") } },
      { details: { big: raw("9007199254740994") } },
    );
    expect(nested).toHaveLength(1);
    expect(nested[0]?.path).toBe("/details/big");
    expect(JSON.stringify(nested)).toContain("9007199254740994");
  });
  it("merges nested raw numbers as single values", () => {
    const raw = (JSON as unknown as { rawJSON?: (value: string) => unknown })
      .rawJSON;
    if (!raw) return;
    const result = mergeConflict(
      { details: { big: raw("9007199254740993"), safe: "same" } },
      { details: { big: raw("9007199254740994"), safe: "same" } },
      { details: { big: raw("9007199254740995"), safe: "local" } },
    );
    expect(result.conflicts).toEqual(["/details/big"]);
    expect(JSON.stringify(result.merged)).toContain("9007199254740994");
    expect(result.merged.details).toMatchObject({ safe: "local" });
  });
  it("keeps a property named __proto__", () => {
    const parse = (text: string) => JSON.parse(text) as Record<string, unknown>;
    const result = mergeConflict(
      parse('{"meta":{"__proto__":{"a":1},"x":1,"y":1}}'),
      parse('{"meta":{"__proto__":{"a":1},"x":2,"y":1}}'),
      parse('{"meta":{"__proto__":{"a":1},"x":1,"y":2}}'),
    );
    expect(result.conflicts).toEqual([]);
    expect(JSON.stringify(result.merged)).toBe(
      '{"meta":{"__proto__":{"a":1},"x":2,"y":2}}',
    );
  });
});
