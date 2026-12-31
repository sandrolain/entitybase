import { readFile } from "node:fs/promises";
import path from "node:path";
import { describe, expect, it } from "vitest";

const sourceRoot = path.resolve(import.meta.dirname, "..");
const imports = /(?:from\s*|import\s*)["'](\.[^"']+)["']/g;

describe("dashboard import boundary", () => {
  it("does not reach modules containing admin API paths", async () => {
    const visited = new Set<string>();
    const pending = [path.join(sourceRoot, "app/main.tsx")];
    while (pending.length) {
      const file = pending.pop();
      if (!file || visited.has(file)) continue;
      visited.add(file);
      const source = await readFile(file, "utf8");
      expect(source, file).not.toContain("/_admin/");
      for (const match of source.matchAll(imports)) {
        const base = path.resolve(path.dirname(file), match[1] ?? "");
        const candidates = [
          base,
          `${base}.ts`,
          `${base}.tsx`,
          path.join(base, "index.ts"),
          path.join(base, "index.tsx"),
        ];
        for (const candidate of candidates) {
          try {
            await readFile(candidate);
            pending.push(candidate);
            break;
          } catch {
            /* try next extension */
          }
        }
      }
    }
  });
});
