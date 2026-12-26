import { describe, expect, it } from "vitest";
import {
  addField,
  canBeReadOnly,
  changeType,
  choicesError,
  choicesText,
  duplicateField,
  entityNameError,
  fieldNameError,
  fieldShape,
  hiddenSettings,
  limitError,
  limitsOf,
  limitText,
  moveField,
  offsetInText,
  readFields,
  removeField,
  renameField,
  setChoices,
  setLimit,
  setNullable,
} from "./field-model";
import { parseJson } from "./json";
import { formatJson, type JsonObject } from "./json-document";

const object = (text: string) => parseJson(text) as JsonObject;
const limit = (type: "string" | "integer" | "number", key: string) => {
  const found = limitsOf(type).find((item) => item.key === key);
  if (!found) throw new Error(key);
  return found;
};

describe("field rules", () => {
  it("shows only schemas that the form can represent", () => {
    expect(fieldShape({ type: ["string", "null"] })).toEqual({
      kind: "simple",
      type: "string",
      nullable: true,
    });
    for (const schema of [
      true,
      {},
      { type: "null" },
      { type: ["string", "integer"] },
      { type: "string", anyOf: [] },
      { $ref: "#/$defs/a" },
    ])
      expect(fieldShape(schema).kind).toBe("advanced");
  });

  it("keeps the exact spelling of large numbers", () => {
    const schema = object('{"type":"integer","maximum":9007199254740993}');
    const maximum = limit("integer", "maximum");
    expect(limitText(schema, maximum)).toBe("9007199254740993");
    const next = setLimit(schema, maximum, "9007199254740995");
    expect(JSON.stringify(next)).toContain("9007199254740995");
    expect(JSON.stringify(setNullable(schema, "integer", true))).toContain(
      "9007199254740993",
    );
    expect(setLimit(schema, maximum, "")).toEqual({ type: "integer" });
  });

  it("checks limits before they are applied", () => {
    expect(limitError(limit("string", "minLength"), "-1")).toBeTruthy();
    expect(limitError(limit("string", "minLength"), "0")).toBeNull();
    expect(limitError(limit("string", "pattern"), "[")).toBeTruthy();
    expect(limitError(limit("integer", "minimum"), "1.5")).toBeTruthy();
    expect(limitError(limit("number", "multipleOf"), "0")).toBeTruthy();
    expect(limitError(limit("number", "multipleOf"), "0.01")).toBeNull();
  });

  it("keeps null in the allowed values in step with the type", () => {
    const schema = object('{"type":"string","enum":["a","b"]}');
    const nullable = setNullable(schema, "string", true);
    expect(nullable).toEqual({
      type: ["string", "null"],
      enum: ["a", "b", null],
    });
    expect(choicesText(nullable, "string")).toBe("a\nb");
    expect(setChoices(nullable, "string", true, "c").enum).toEqual(["c", null]);
    expect(setNullable(nullable, "string", false)).toEqual(schema);
    expect(setChoices(schema, "string", false, "")).toEqual({ type: "string" });
    expect(choicesText(object('{"enum":["a",1]}'), "string")).toBeNull();
    expect(choicesError("a\na", "string")).toBeTruthy();
    expect(choicesError("1\nx", "integer")).toBeTruthy();
  });

  it("removes only the settings that a new type cannot use", () => {
    const text = object(
      '{"type":["string","null"],"description":"d","minLength":1,"x-note":1}',
    );
    expect(changeType(text, "integer")).toEqual({
      schema: { type: ["integer", "null"], description: "d", "x-note": 1 },
      removed: ["minLength"],
    });
    const number = object('{"type":"number","minimum":1.5,"maximum":9}');
    expect(changeType(number, "integer")).toEqual({
      schema: { type: "integer", maximum: 9 },
      removed: ["minimum"],
    });
    const list = changeType({ type: "string" }, "array").schema;
    expect(list).toEqual({ type: "array", items: { type: "string" } });
    expect(changeType(list, "string")).toEqual({
      schema: { type: "string" },
      removed: [],
    });
  });

  it("names the settings that the form does not show", () => {
    expect(
      hiddenSettings(
        object('{"type":"string","minLength":"x","const":"a","readOnly":true}'),
      ),
    ).toEqual(["minLength", "const"]);
  });
});

describe("field lists", () => {
  const schema = object(
    '{"type":"object","required":["b","a"],"properties":{"a":{"type":"string"},"b":{"type":"integer","maximum":9007199254740993}}}',
  );
  const names = (next: JsonObject) =>
    readFields(next)?.map(
      (field) => `${field.name}${field.required ? "*" : ""}`,
    );

  it("renames, copies, moves and removes fields", () => {
    const renamed = renameField(schema, "b", "c");
    expect(names(renamed)).toEqual(["a*", "c*"]);
    expect(renamed.required).toEqual(["c", "a"]);
    const copied = duplicateField(schema, "b");
    expect(copied.name).toBe("b_copy");
    expect(names(copied.schema)).toEqual(["a*", "b*", "b_copy*"]);
    expect(formatJson(copied.schema).match(/9007199254740993/g)).toHaveLength(
      2,
    );
    expect(names(moveField(schema, "b", -1))).toEqual(["b*", "a*"]);
    const removed = removeField(removeField(schema, "a"), "b");
    expect(removed).toEqual({ type: "object", properties: {} });
    expect(addField(addField(removed).schema).name).toBe("field_2");
    expect(names(schema)).toEqual(["a*", "b*"]);
  });

  it("refuses lists that it cannot represent", () => {
    expect(readFields(object('{"required":"a"}'))).toBeNull();
    expect(readFields(object('{"properties":[]}'))).toBeNull();
  });

  it("applies the server's name rules", () => {
    expect(fieldNameError("a", ["a"], 1)).toBeTruthy();
    expect(fieldNameError("Title", [], 1)).toBeTruthy();
    expect(fieldNameError("Title", [], 2)).toBeNull();
    expect(fieldNameError("id", [], 1)).toBeTruthy();
    expect(entityNameError("system")).toBeTruthy();
    expect(entityNameError("a".repeat(64))).toBeTruthy();
    expect(entityNameError("notes")).toBeNull();
  });

  it("offers read-only only where the server enforces it", () => {
    const at = (...parts: string[]) => canBeReadOnly(["schema", ...parts]);
    expect(at("properties", "a", "properties", "b")).toBe(true);
    expect(at("properties", "a", "items", "properties", "b")).toBe(false);
    expect(at("properties", "a", "properties", "City")).toBe(false);
  });

  it("finds a part in formatted text only", () => {
    const text = formatJson(schema);
    const path = ["properties", "b"];
    expect(text.slice(offsetInText(text, schema, path))).toMatch(
      /^\{\s+"type": "integer"/,
    );
    expect(offsetInText(JSON.stringify(schema), schema, path)).toBe(0);
  });
});
