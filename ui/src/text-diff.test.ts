import { describe, expect, it } from "vitest";
import { type DiffLine, diffLines, withContext } from "./text-diff";

const side = (lines: DiffLine[], other: "added" | "removed") =>
  lines.filter((line) => line.kind !== other).map((line) => line.text);
const changes = (lines: DiffLine[]) =>
  lines.filter((line) => line.kind !== "same").length;

/** The number of changes found by comparing every pair of lines. */
function fewest(a: string[], b: string[]): number {
  let row = b.map((_, index) => index + 1);
  row.unshift(0);
  a.forEach((line, i) => {
    const next = [i + 1];
    b.forEach((other, j) => {
      next.push(
        line === other
          ? (row[j] as number)
          : 1 + Math.min(row[j + 1] as number, next[j] as number),
      );
    });
    row = next;
  });
  return row[b.length] as number;
}

describe("text differences", () => {
  it("rebuilds both texts with the fewest changes", () => {
    let seed = 7;
    const random = (limit: number) => {
      seed = (seed * 48271) % 2147483647;
      return seed % limit;
    };
    const text = () =>
      Array.from({ length: 1 + random(14) }, () => "abcd"[random(4)] as string);
    for (let round = 0; round < 500; round++) {
      const [a, b] = [text(), text()];
      const lines = diffLines(a.join("\n"), b.join("\n"));
      expect(side(lines, "added")).toEqual(a);
      expect(side(lines, "removed")).toEqual(b);
      expect(changes(lines)).toBe(fewest(a, b));
    }
  });

  it("compares with nothing and stays quick when all changes", () => {
    expect(diffLines("", "a\nb").map((line) => line.kind)).toEqual([
      "added",
      "added",
    ]);
    expect(diffLines("a", "a")).toEqual([{ kind: "same", text: "a" }]);
    const many = (mark: string) =>
      Array.from({ length: 8000 }, (_, index) => mark + index).join("\n");
    const started = performance.now();
    expect(changes(diffLines(many("a"), many("b")))).toBe(16000);
    expect(performance.now() - started).toBeLessThan(1000);
  });

  it("hides the lines far from a change", () => {
    const lines = Array.from({ length: 20 }, (_, index) => String(index));
    const changed = lines.map((line) => (line === "10" ? "x" : line));
    const parts = withContext(diffLines(lines.join("\n"), changed.join("\n")));
    expect(
      parts.map((part) =>
        part.kind === "gap" ? `gap ${part.count}` : part.text,
      ),
    ).toEqual(["gap 7", "7", "8", "9", "10", "x", "11", "12", "13", "gap 6"]);
  });
});
