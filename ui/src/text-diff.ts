export interface DiffLine {
  kind: "same" | "added" | "removed";
  text: string;
}

// The work grows with the square of the number of differences.
const MAX_CHANGES = 1500;

/** Compares two texts line by line, with the fewest changes possible. */
export function diffLines(before: string, after: string): DiffLine[] {
  const a = before === "" ? [] : before.split("\n");
  const b = after === "" ? [] : after.split("\n");
  let start = 0;
  while (start < a.length && start < b.length && a[start] === b[start]) start++;
  let end = 0;
  while (
    end < a.length - start &&
    end < b.length - start &&
    a[a.length - 1 - end] === b[b.length - 1 - end]
  )
    end++;
  const line = (kind: DiffLine["kind"]) => (text: string) => ({ kind, text });
  return [
    ...a.slice(0, start).map(line("same")),
    ...diffMiddle(
      a.slice(start, a.length - end),
      b.slice(start, b.length - end),
    ),
    ...a.slice(a.length - end).map(line("same")),
  ];
}

/** The greedy algorithm of Myers: "An O(ND) Difference Algorithm". */
function diffMiddle(a: string[], b: string[]): DiffLine[] {
  const everything: DiffLine[] = [
    ...a.map((text) => ({ kind: "removed" as const, text })),
    ...b.map((text) => ({ kind: "added" as const, text })),
  ];
  if (a.length === 0 || b.length === 0) return everything;
  const limit = Math.min(a.length + b.length, MAX_CHANGES);
  const reach = new Int32Array(2 * limit + 3);
  const middle = limit + 1;
  const at = (points: Int32Array, k: number) => points[k] ?? 0;
  const goesDown = (points: Int32Array, center: number, d: number, k: number) =>
    k === -d ||
    (k !== d && at(points, center + k - 1) < at(points, center + k + 1));
  const steps: Int32Array[] = [];
  for (let d = 0; d <= limit; d++) {
    // Only the part that this step can read is kept.
    steps.push(reach.slice(middle - d - 1, middle + d + 2));
    for (let k = -d; k <= d; k += 2) {
      let x = goesDown(reach, middle, d, k)
        ? at(reach, middle + k + 1)
        : at(reach, middle + k - 1) + 1;
      while (x < a.length && x - k < b.length && a[x] === b[x - k]) x++;
      reach[middle + k] = x;
      if (x >= a.length && x - k >= b.length) return walkBack(a, b, steps);
    }
  }
  return everything;

  function walkBack(a: string[], b: string[], steps: Int32Array[]) {
    const lines: DiffLine[] = [];
    let x = a.length;
    let y = b.length;
    const same = () => {
      x--;
      y--;
      lines.push({ kind: "same", text: a[x] ?? "" });
    };
    for (let d = steps.length - 1; d > 0; d--) {
      const points = steps[d] as Int32Array;
      const center = d + 1;
      const k = x - y;
      const down = goesDown(points, center, d, k);
      const fromX = at(points, center + (down ? k + 1 : k - 1));
      const fromY = fromX - (down ? k + 1 : k - 1);
      while (x > fromX && y > fromY) same();
      if (down) lines.push({ kind: "added", text: b[--y] ?? "" });
      else lines.push({ kind: "removed", text: a[--x] ?? "" });
    }
    while (x > 0) same();
    return lines.reverse();
  }
}

export type DiffPart = DiffLine | { kind: "gap"; count: number };

/** Hides the unchanged lines that are far from every change. */
export function withContext(lines: DiffLine[], context = 3): DiffPart[] {
  const parts: DiffPart[] = [];
  let index = 0;
  while (index < lines.length) {
    let end = index;
    while (lines[end]?.kind === "same") end++;
    const before = index === 0 ? 0 : context;
    const after = end === lines.length ? 0 : context;
    const count = end - index - before - after;
    // A gap of one line would take the place of the line itself.
    if (count > 1)
      parts.push(
        ...lines.slice(index, index + before),
        { kind: "gap", count },
        ...lines.slice(end - after, end),
      );
    else parts.push(...lines.slice(index, end));
    const change = lines[end];
    if (change) parts.push(change);
    index = end + 1;
  }
  return parts;
}
