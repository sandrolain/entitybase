import { describe, expect, it } from "vitest";
import projects from "../../deploy/compose/entities/projects.json";
import reminders from "../../deploy/compose/entities/reminders.json";
import tasks from "../../deploy/compose/entities/tasks.json";
import {
  defaultProblem,
  indexProblem,
  relationProblem,
  searchProblem,
  uniqueProblem,
} from "./definition-parts";
import {
  brokenReferences,
  collectFields,
  fieldPathOf,
  removeReferences,
  renameReferences,
  usesOf,
} from "./field-references";
import { parseJson } from "./json";
import type { JsonObject } from "./json-document";
import { renameIn, setIn } from "./json-document";

const schema = {
  type: "object",
  properties: {
    a: { type: "string" },
    b: { type: ["integer", "null"] },
    list: { type: "array", items: { type: "string" } },
    at: { type: "string", format: "date-time" },
    ab: { type: "string" },
    place: {
      type: "object",
      properties: { a: { type: "string" }, City: { type: "string" } },
    },
    mixed: { type: "string", enum: ["x", 1] },
  },
};
const full: JsonObject = {
  name: "things",
  schema,
  relations: { a: { entity: "others", kind: "one" } },
  defaults: { a: "$auth.sub", "place.a": "x" },
  indexes: ["a", ["b", "a"], { fields: ["ab"], fold: true }, "place.a"],
  unique: [["a", "b"], ["ab"]],
  search: ["ab", "a"],
  rules: {
    read: '"a \\" b" = ab || $old.a = 1e5 && list contains $auth.sub',
    create: "a.owner = $auth.sub && place.a != null",
    update: "public",
    delete: null,
  },
  webhooks: [
    { name: "due", schedule: { field: "at", filter: "a = true" } },
    { name: "hook", events: ["create"] },
  ],
  tests: [
    {
      name: "one",
      record: { id: "1", a: "x", place: { a: "y" } },
      changes: { b: 1 },
      related: { a: { owner: "x" } },
    },
  ],
};
const others = [
  {
    name: "others",
    definition: {
      name: "others",
      schema: { type: "object", properties: { owner: { type: "string" } } },
    },
  },
  {
    name: "third",
    definition: {
      name: "third",
      schema: { type: "object", properties: { thing: { type: "string" } } },
      relations: { thing: { entity: "things", kind: "one" } },
      rules: { read: "thing.ab = $auth.sub && $old.thing != null" },
    },
  },
];
const labels = (items: { where: string; field: string }[]) =>
  items.map((item) => `${item.where}: ${item.field}`);

describe("references to fields", () => {
  it("accepts the bundled definitions, also together", () => {
    const all = [projects, tasks, reminders].map((definition) => ({
      name: definition.name,
      definition,
    }));
    for (const { definition } of all)
      expect(brokenReferences(definition as JsonObject, all)).toEqual([]);
    expect(brokenReferences(full, others)).toEqual([]);
  });

  it("finds every use of a field and not of similar names", () => {
    expect(labels(usesOf(full, others, "a"))).toEqual([
      "index on a: a",
      "index on b + a: a",
      "unique a + b: a",
      "text search: a",
      "default value: a",
      "relation: a",
      "read rule: a",
      "create rule: a",
      "webhook due: a",
      'test "one": a',
    ]);
    expect(labels(usesOf(full, others, "ab")).at(-1)).toBe(
      "entity third, read rule: ab",
    );
    expect(labels(usesOf(full, others, "place"))).toContain(
      "create rule: place.a",
    );
    expect(labels(usesOf(full, others, "at"))).toEqual(["webhook due: at"]);
  });

  it("follows a rename and reports the rest", () => {
    const rename = (from: string, to: string) =>
      renameReferences(
        renameIn(full, ["schema", "properties"], from, to) as JsonObject,
        from,
        to,
      );
    const next = rename("a", "z");
    expect(next).toMatchObject({
      relations: { z: { entity: "others", kind: "one" } },
      defaults: { z: "$auth.sub", "place.a": "x" },
      indexes: ["z", ["b", "z"], { fields: ["ab"], fold: true }, "place.a"],
      unique: [["z", "b"], ["ab"]],
      search: ["ab", "z"],
    });
    expect(labels(brokenReferences(next, others))).toEqual([
      "read rule: a",
      "create rule: a.owner",
      "webhook due: a",
      'test "one": a',
    ]);
    expect(rename("place", "spot")).toMatchObject({
      defaults: { "spot.a": "x" },
      indexes: ["a", ["b", "a"], { fields: ["ab"], fold: true }, "spot.a"],
    });
  });

  it("removes the entries of a deleted field", () => {
    const next = removeReferences(full, "a");
    expect(next.relations).toBeUndefined();
    expect(next).toMatchObject({
      defaults: { "place.a": "x" },
      indexes: [{ fields: ["ab"], fold: true }, "place.a"],
      unique: [["ab"]],
      search: ["ab"],
    });
    expect(next.rules).toBe(full.rules);
  });

  it("treats a reveal rule like the other rules", () => {
    const secret: JsonObject = {
      name: "notes",
      schema: {
        type: "object",
        properties: {
          owner: { type: "string" },
          readers: { type: "array", items: { type: "string" } },
        },
      },
      secrets: { value: { maxSize: "16KB" } },
      rules: {
        read: "owner = $auth.sub",
        reveal: "readers contains $auth.sub",
      },
    };
    expect(brokenReferences(secret, [])).toEqual([]);
    expect(labels(usesOf(secret, [], "readers"))).toEqual([
      "reveal rule: readers",
    ]);
    // Like the other rules, the reveal rule is reported and not rewritten.
    const renamed = renameReferences(
      renameIn(
        secret,
        ["schema", "properties"],
        "readers",
        "members",
      ) as JsonObject,
      "readers",
      "members",
    );
    expect(renamed.rules).toEqual(secret.rules);
    expect(labels(brokenReferences(renamed, []))).toEqual([
      "reveal rule: readers",
    ]);
    expect(removeReferences(secret, "readers").rules).toBe(secret.rules);
  });

  it("reports fields missing from a related entity", () => {
    const changed = setIn(full, ["rules", "create"], "a.gone = 1");
    expect(labels(brokenReferences(changed as JsonObject, others))).toEqual([
      "create rule: gone",
    ]);
    // Without the other entity nothing can be said about it.
    expect(brokenReferences(changed as JsonObject, [])).toEqual([]);
  });

  it("names only the fields that the server can use", () => {
    expect([...collectFields(schema).keys()]).toEqual([
      "a",
      "b",
      "list",
      "at",
      "ab",
      "place",
      "place.a",
      "mixed",
    ]);
    const path = ["schema", "properties", "place", "properties", "a"];
    expect(fieldPathOf(path)).toBe("place.a");
    expect(
      fieldPathOf(["schema", "properties", "list", "items", "properties", "a"]),
    ).toBeNull();
  });
});

describe("checks of the other parts", () => {
  const fields = collectFields(schema);

  it("applies the server's rules", () => {
    const index = (entry: unknown) => indexProblem([entry], 0, fields);
    for (const good of ["list", "a", ["a", "b"], { fields: ["a"], fold: true }])
      expect(index(good)).toBeNull();
    for (const bad of [
      "gone",
      "place",
      "mixed",
      ["a", "list"],
      ["a", "a"],
      { fields: ["b"], fold: true },
      { fields: ["a", "ab"], fold: true },
    ])
      expect(index(bad)).toBeTruthy();
    expect(indexProblem(["a", { fields: ["a"] }], 1, fields)).toContain("Same");
    expect(
      indexProblem(["a", { fields: ["a"], fold: true }], 1, fields),
    ).toBeNull();
    expect(
      uniqueProblem(
        [
          ["a", "b"],
          ["b", "a"],
        ],
        1,
        fields,
      ),
    ).toBeNull();
    expect(uniqueProblem([["list"]], 0, fields)).toBeTruthy();
    expect(searchProblem(["a", "b"], fields)).toBeTruthy();
    expect(searchProblem(["a", "place.a"], fields)).toBeNull();
  });

  it("checks relations and defaults", () => {
    const relation = (name: string, kind: string, entity = "others") =>
      relationProblem(name, { entity, kind, onDelete: "restrict" }, fields, [
        "others",
      ]);
    expect(relation("a", "one")).toBeNull();
    expect(relation("list", "many")).toBeNull();
    expect(relation("a", "many")).toBeTruthy();
    expect(relation("a", "one", "gone")).toBeTruthy();
    const value = (name: string, item: unknown) =>
      defaultProblem(name, item, full, fields);
    expect(value("a", "$auth.sub")).toBeNull();
    expect(value("a", "$auth.roles")).toBeTruthy();
    expect(value("b", "$auth.sub")).toBeTruthy();
    expect(value("b", 1.5)).toBeTruthy();
    expect(value("b", 2)).toBeNull();
    expect(value("mixed", "y")).toBeTruthy();
  });
});

it("accepts a field type of any shape", () => {
  const definition = parseJson(
    '{"schema":{"properties":{"a":{"type":{"toString":null}}}},"indexes":[["a"]]}',
  ) as JsonObject;
  expect(() => brokenReferences(definition, [])).not.toThrow();
});
