import { describe, expect, it } from "vitest";
import { formatLicenses, packageFromModulePath } from "./licenses";

describe("packageFromModulePath", () => {
  it("finds a regular package path", () => {
    expect(packageFromModulePath("/app/node_modules/react/index.js")).toEqual({
      name: "react",
      root: "/app/node_modules/react",
    });
  });

  it("finds a scoped package", () => {
    expect(
      packageFromModulePath("/app/node_modules/@scope/pkg/dist/index.js"),
    ).toEqual({
      name: "@scope/pkg",
      root: "/app/node_modules/@scope/pkg",
    });
  });

  it("chooses the innermost nested package", () => {
    expect(
      packageFromModulePath(
        "/app/node_modules/outer/node_modules/@scope/inner/index.js",
      ),
    ).toEqual({
      name: "@scope/inner",
      root: "/app/node_modules/outer/node_modules/@scope/inner",
    });
  });

  it("ignores files outside node_modules", () => {
    expect(packageFromModulePath("/app/src/main.tsx")).toBeNull();
  });
});

describe("formatLicenses", () => {
  it("sorts packages and includes declarations and complete license files deterministically", () => {
    const records = [
      {
        name: "zeta",
        version: "2.0.0",
        license: "Apache-2.0",
        files: [{ name: "LICENSE", text: "Z license\n" }],
      },
      {
        name: "alpha",
        version: "1.0.0",
        license: "MIT",
        files: [
          { name: "NOTICE", text: "Notice text\n" },
          { name: "LICENSE", text: "Full license text\n" },
        ],
      },
    ];
    expect(formatLicenses(records)).toBe(
      "alpha\nVersion: 1.0.0\nLicense: MIT\n\n--- LICENSE ---\nFull license text\n\n--- NOTICE ---\nNotice text\n\n\nzeta\nVersion: 2.0.0\nLicense: Apache-2.0\n\n--- LICENSE ---\nZ license\n",
    );
    expect(formatLicenses(records)).toBe(
      formatLicenses([...records].reverse()),
    );
  });
});
