import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useState } from "react";
import { buttonStyle } from "../form-controls";
import { ApiError } from "../request";
import { EmptyState, LoadingState } from "../states";
import { getEntityMetadata } from "./data-api";
import {
  listTrash,
  permanentlyDeleteTrash,
  restoreTrash,
  type TrashItem,
} from "./trash-api";

export function trashProblem(error: unknown) {
  if (error instanceof ApiError)
    return (
      (
        {
          403: "You do not have permission to view or change this trash.",
          404: "This entity or trash record could not be found.",
          409: "The trash record changed. Reload and try again.",
          412: "The record changed. Reload and try again.",
          413: "The request is too large.",
          415: "The request type is not supported.",
        } as Record<number, string>
      )[error.status] ?? error.title
    );
  return error instanceof Error ? error.message : "Could not load trash.";
}
function date(value: string) {
  const parsed = new Date(value);
  return Number.isNaN(parsed.valueOf())
    ? "Unknown"
    : new Intl.DateTimeFormat(undefined, {
        dateStyle: "medium",
        timeStyle: "short",
      }).format(parsed);
}
function knownExpiry(value: string) {
  return value && !value.startsWith("0001-01-01");
}
function titleOf(item: TrashItem) {
  return item.title?.trim() ?? "";
}
// Names the record for screen readers; the title alone can repeat, the ID cannot.
function recordLabel(item: TrashItem) {
  const title = titleOf(item);
  return title ? `${title} (${item.record_id})` : item.record_id;
}

export function TrashPage({
  entity,
  authDisabled = false,
}: {
  entity: string;
  authDisabled?: boolean;
}) {
  const [items, setItems] = useState<TrashItem[]>([]);
  const [cursor, setCursor] = useState("");
  const [next, setNext] = useState("");
  const [page, setPage] = useState(1);
  const [operations, setOperations] = useState<string[]>([]);
  const [label, setLabel] = useState("");
  const client = useQueryClient();
  const [ready, setReady] = useState(false);
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const load = useCallback(
    async (after: string, pageNumber: number) => {
      setReady(false);
      setError("");
      try {
        const [metadata, result] = await Promise.all([
          getEntityMetadata(entity, { authDisabled }),
          listTrash(entity, after, { authDisabled }),
        ]);
        setOperations(metadata.operations);
        setLabel(metadata.label || entity);
        setItems(result.items);
        setNext(result.next_cursor);
        setCursor(after);
        setPage(pageNumber);
      } catch (cause) {
        setError(trashProblem(cause));
      } finally {
        setReady(true);
      }
    },
    [entity, authDisabled],
  );
  useEffect(() => {
    void load("", 1);
  }, [load]);
  const restore = async (item: TrashItem) => {
    setBusy(item.id);
    setError("");
    try {
      await restoreTrash(entity, item.id, { authDisabled });
      void client.invalidateQueries({ queryKey: ["app", "records", entity] });
      await load(cursor, page);
    } catch (cause) {
      setError(trashProblem(cause));
    } finally {
      setBusy("");
    }
  };
  const remove = async (item: TrashItem) => {
    const title = titleOf(item);
    const name = title
      ? `“${title}” (${item.record_id})`
      : `“${item.record_id}”`;
    if (
      !window.confirm(
        `Permanently delete record ${name}? This cannot be undone.`,
      )
    )
      return;
    setBusy(item.id);
    setError("");
    try {
      await permanentlyDeleteTrash(entity, item.id, { authDisabled });
      await load(cursor, page);
    } catch (cause) {
      setError(trashProblem(cause));
    } finally {
      setBusy("");
    }
  };
  // The server asks for the same permission to restore and to delete forever.
  const canManage = operations.includes("restore");
  return (
    <section className="space-y-4">
      <header className="space-y-1">
        <a
          href={`#/e/${encodeURIComponent(entity)}`}
          className="text-sm text-primary underline"
        >
          ← {label || entity}
        </a>
        <h2 className="text-xl font-semibold">Trash</h2>
        <p className="text-sm text-muted-foreground">
          Deleted records are kept here until they expire.
        </p>
      </header>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {!ready ? (
        <LoadingState label="Loading trash…" />
      ) : items.length === 0 ? (
        <EmptyState
          title="Trash is empty"
          description="Deleted records will appear here."
        />
      ) : (
        <>
          <ul className="space-y-2">
            {items.map((item) => (
              <li
                key={item.id}
                className="flex flex-wrap items-center gap-3 rounded-lg border bg-card p-4"
              >
                <div className="min-w-0 flex-1">
                  <h3 className="truncate font-medium">
                    {titleOf(item) || item.record_id}
                  </h3>
                  {titleOf(item) ? (
                    <p className="truncate text-xs text-muted-foreground">
                      {item.record_id}
                    </p>
                  ) : null}
                  <p className="text-sm text-muted-foreground">
                    Deleted {date(item.deleted_at)}
                    {knownExpiry(item.expires_at)
                      ? ` · Expires ${date(item.expires_at)}`
                      : " · No expiry set"}
                  </p>
                </div>
                {canManage && (
                  <button
                    className={buttonStyle}
                    type="button"
                    disabled={Boolean(busy)}
                    aria-label={`Restore ${recordLabel(item)}`}
                    onClick={() => void restore(item)}
                  >
                    Restore
                  </button>
                )}
                {canManage && (
                  <button
                    className={buttonStyle}
                    type="button"
                    disabled={Boolean(busy)}
                    aria-label={`Delete forever ${recordLabel(item)}`}
                    onClick={() => void remove(item)}
                  >
                    Delete forever
                  </button>
                )}
              </li>
            ))}
          </ul>
          <nav className="flex items-center gap-3" aria-label="Trash pages">
            <button
              className={buttonStyle}
              type="button"
              disabled={!cursor || Boolean(busy)}
              onClick={() => void load("", 1)}
            >
              First page
            </button>
            <span className="text-sm text-muted-foreground">Page {page}</span>
            <button
              className={buttonStyle}
              type="button"
              disabled={!next || Boolean(busy)}
              onClick={() => void load(next, page + 1)}
            >
              Next page
            </button>
          </nav>
        </>
      )}
    </section>
  );
}
