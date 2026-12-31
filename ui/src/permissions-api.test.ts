import { describe, expect, it } from "vitest";
import { readDraft, writeDraft } from "./drafts";
import { parseJson } from "./json";
import { formatJson } from "./json-document";
import {
  parseAccessResults,
  parsePermissions,
  roleRule,
  unknownRoles,
  updateDefinitionRules,
} from "./permissions-api";

const permissionData = {
  version: 3,
  known_roles: ["ops"],
  operations: [
    { operation: "read", kind: "none", roles: [] },
    { operation: "create", kind: "public", roles: [] },
    { operation: "update", kind: "roles", roles: ["ops"] },
    {
      operation: "delete",
      kind: "complex",
      roles: [],
      rule: "owner = $auth.sub",
    },
    {
      operation: "restore",
      kind: "roles",
      roles: ["ops"],
      inherited_from: "delete",
    },
  ],
};

describe("permissions response parsing", () => {
  it("accepts strict kinds, role lists and inherited restore", () => {
    expect(parsePermissions(permissionData).operations[4]).toEqual({
      operation: "restore",
      kind: "roles",
      roles: ["ops"],
      inherited_from: "delete",
    });
  });
  it("reads the empty lists that the server leaves out", () => {
    expect(
      parsePermissions({
        version: 1,
        operations: [
          { operation: "read", kind: "complex", rule: "owner = $auth.sub" },
          { operation: "create", kind: "none" },
        ],
        known_roles: [],
      }).operations.map((item) => item.roles),
    ).toEqual([[], []]);
    expect(
      parseAccessResults({
        operations: [{ operation: "read", result: "yes" }],
      }),
    ).toEqual([{ operation: "read", result: "yes", depends_on: [] }]);
  });
  it("rejects malformed or duplicate operations", () => {
    expect(() =>
      parsePermissions({
        ...permissionData,
        operations: [{ operation: "read", kind: "wat", roles: [] }],
      }),
    ).toThrow("Invalid permissions response");
    expect(() =>
      parsePermissions({
        ...permissionData,
        operations: [
          permissionData.operations[0],
          permissionData.operations[0],
        ],
      }),
    ).toThrow("Invalid permissions response");
  });
  it("parses all server test outcomes and dependencies", () => {
    expect(
      parseAccessResults({
        operations: [
          { operation: "read", result: "yes", depends_on: [] },
          { operation: "update", result: "no", depends_on: [] },
          {
            operation: "delete",
            result: "depends",
            depends_on: ["record", "subject", "tenant"],
          },
        ],
      }).map(({ result, depends_on }) => [result, depends_on]),
    ).toEqual([
      ["yes", []],
      ["no", []],
      ["depends", ["record", "subject", "tenant"]],
    ]);
    expect(() =>
      parseAccessResults({
        operations: [{ operation: "read", result: "maybe", depends_on: [] }],
      }),
    ).toThrow("Invalid access test response");
  });
});

describe("permission definition drafts", () => {
  const definition = parseJson(
    '{"name":"things","schema":{"maximum":9007199254740993},"rules":{"read":"owner = $auth.sub","delete":"owner = $auth.sub","reveal":"private_rule"},"metadata":{"keep":true}}',
  );
  const edit = (change: Parameters<typeof updateDefinitionRules>[1]) =>
    parseJson(formatJson(updateDefinitionRules(definition, change)));
  it("covers every none, public and roles transition", () => {
    const sources = [
      { kind: "none", rule: undefined },
      { kind: "public", rule: "public" },
      { kind: "roles", rule: '$auth.roles contains "old"' },
    ] as const;
    const targets = [
      { kind: "none", value: undefined },
      { kind: "public", value: "public" },
      { kind: "roles", value: '$auth.roles contains "ops"' },
    ] as const;
    for (const source of sources) {
      for (const target of targets) {
        const starting = {
          name: "things",
          rules: {
            ...(source.rule === undefined ? {} : { read: source.rule }),
          },
        };
        const changed = parseJson(
          formatJson(
            updateDefinitionRules(starting, {
              read: {
                kind: target.kind,
                roles: target.kind === "roles" ? ["ops"] : [],
              },
            }),
          ),
        ) as { rules: Record<string, unknown> };
        expect(changed.rules.read).toBe(target.value);
      }
    }
    expect(
      (
        edit({ read: { kind: "none", roles: [] } }) as {
          rules: Record<string, unknown>;
        }
      ).rules.delete,
    ).toBe("owner = $auth.sub");
  });
  it("leaves complex rules untouched and keeps large number spellings", () => {
    const changed = formatJson(
      updateDefinitionRules(definition, {
        read: { kind: "public", roles: [] },
      }),
    );
    expect(changed).toContain("9007199254740993");
    const parsed = parseJson(changed) as {
      rules: Record<string, unknown>;
      metadata: unknown;
    };
    expect(parsed.rules.reveal).toBe("private_rule");
    expect(parsed.rules.delete).toBe("owner = $auth.sub");
    expect(parsed.metadata).toEqual({ keep: true });
  });
  it("quotes group names as JSON and rejects names the rule grammar cannot encode", () => {
    expect(roleRule(['a"b', "c\\d"])).toBe(
      '$auth.roles contains "a\\"b" || $auth.roles contains "c\\\\d"',
    );
    expect(roleRule(["line\nbreak"])).toBe(
      '$auth.roles contains "line\\nbreak"',
    );
    expect(() => roleRule(["\ud800"])).toThrow("cannot be represented");
  });
  it("flags unknown group names and does not replace an existing draft", () => {
    expect(unknownRoles(["ops", "typo"], ["ops"])).toEqual(["typo"]);
    sessionStorage.clear();
    const saved = {
      text: "existing",
      base: 3,
      savedAt: new Date().toISOString(),
    };
    expect(writeDraft("anna", "things", saved)).toBe(true);
    expect(readDraft("anna", "things")).toEqual(saved);
  });
});
