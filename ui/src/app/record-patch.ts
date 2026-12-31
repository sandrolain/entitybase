import type { PatchOperation } from "./records-api";

const same = (left: unknown, right: unknown) =>
  JSON.stringify(left) === JSON.stringify(right);
const rawJson = (value: unknown) =>
  typeof (JSON as unknown as { isRawJSON?: (item: unknown) => boolean })
    .isRawJSON === "function" &&
  (JSON as unknown as { isRawJSON: (item: unknown) => boolean }).isRawJSON(
    value,
  );
const escapePointerPart = (part: string) =>
  part.replaceAll("~", "~0").replaceAll("/", "~1");

export function diffRecord(
  original: Record<string, unknown>,
  edited: Record<string, unknown>,
): PatchOperation[] {
  const operations: PatchOperation[] = [];
  const visit = (before: unknown, after: unknown, path: string) => {
    if (same(before, after)) return;
    if (
      before &&
      after &&
      typeof before === "object" &&
      typeof after === "object" &&
      !rawJson(before) &&
      !rawJson(after) &&
      !Array.isArray(before) &&
      !Array.isArray(after)
    ) {
      const oldObject = before as Record<string, unknown>;
      const newObject = after as Record<string, unknown>;
      for (const key of Object.keys(oldObject)) {
        const child = `${path}/${escapePointerPart(key)}`;
        if (!Object.hasOwn(newObject, key))
          operations.push({ op: "remove", path: child });
        else visit(oldObject[key], newObject[key], child);
      }
      for (const key of Object.keys(newObject)) {
        if (!Object.hasOwn(oldObject, key))
          operations.push({
            op: "add",
            path: `${path}/${escapePointerPart(key)}`,
            value: newObject[key],
          });
      }
      return;
    }
    operations.push({
      op: before === undefined ? "add" : "replace",
      path,
      value: after,
    });
  };
  visit(original, edited, "");
  return operations;
}

export function mergeConflict<T extends Record<string, unknown>>(
  original: T,
  theirs: T,
  yours: T,
): { merged: T; conflicts: string[] } {
  const conflicts: string[] = [];
  const visit = (
    before: unknown,
    remote: unknown,
    local: unknown,
    path: string,
    had: boolean,
    hasRemote: boolean,
    hasLocal: boolean,
  ): unknown => {
    if (
      before &&
      remote &&
      local &&
      typeof before === "object" &&
      typeof remote === "object" &&
      typeof local === "object" &&
      !Array.isArray(before) &&
      !Array.isArray(remote) &&
      !Array.isArray(local) &&
      !rawJson(before) &&
      !rawJson(remote) &&
      !rawJson(local)
    ) {
      const oldObject = before as Record<string, unknown>;
      const remoteObject = remote as Record<string, unknown>;
      const localObject = local as Record<string, unknown>;
      const out: Record<string, unknown> = {};
      for (const key of new Set([
        ...Object.keys(oldObject),
        ...Object.keys(remoteObject),
        ...Object.keys(localObject),
      ])) {
        const hasB = Object.hasOwn(oldObject, key);
        const hasR = Object.hasOwn(remoteObject, key);
        const hasL = Object.hasOwn(localObject, key);
        const value = visit(
          oldObject[key],
          remoteObject[key],
          localObject[key],
          `${path}/${escapePointerPart(key)}`,
          hasB,
          hasR,
          hasL,
        );
        // Plain assignment would lose a key named __proto__.
        if (value !== undefined)
          Object.defineProperty(out, key, {
            value,
            configurable: true,
            enumerable: true,
            writable: true,
          });
      }
      return out;
    }
    const remoteChanged = had !== hasRemote || !same(before, remote);
    const localChanged = had !== hasLocal || !same(before, local);
    if (
      localChanged &&
      remoteChanged &&
      (hasLocal !== hasRemote || !same(local, remote))
    ) {
      conflicts.push(path);
      return remote;
    }
    if (!localChanged) return remote;
    if (!hasLocal) return undefined;
    return local;
  };
  const merged = visit(original, theirs, yours, "", true, true, true) as T;
  return { merged, conflicts };
}
