import { useRef, useState } from "react";
import { buttonStyle, SelectField } from "../form-controls";
import { ApiError, UnreachableError } from "../request";
import type { EntityMetadata } from "./data-api";
import { object } from "./data-api";
import { displayValue } from "./entity-list";
import { RecordForm } from "./record-form";
import type { AppRecord, BatchOperation } from "./records-api";
import { batchRecords } from "./records-api";

export function bulkFields(metadata: EntityMetadata) {
  if (!object(metadata.schema) || !object(metadata.schema.properties))
    return [];
  const required = Array.isArray(metadata.schema.required)
    ? metadata.schema.required
    : [];
  const assigned = new Set(
    Array.isArray(metadata.assigned) ? metadata.assigned : [],
  );
  return Object.entries(metadata.schema.properties).flatMap(
    ([name, schema]) => {
      if (
        !object(schema) ||
        schema.readOnly === true ||
        assigned.has(name) ||
        metadata.files.some((item) => item.field === name) ||
        metadata.secrets.some((item) => item.field === name)
      )
        return [];
      const relation = metadata.relations.find((item) => item.field === name);
      const simpleType = ["string", "integer", "number", "boolean"].includes(
        String(schema.type),
      );
      const scalarChoice =
        Array.isArray(schema.enum) &&
        schema.enum.every(
          (value) =>
            value === null ||
            ["string", "number", "boolean"].includes(typeof value),
        );
      if (!relation && !simpleType && !scalarChoice) return [];
      if (relation && relation.kind !== "one") return [];
      if (relation && !relation.accessible) return [];
      return [{ name, schema, required: required.includes(name), relation }];
    },
  );
}

export function titleOf(record: AppRecord, metadata: EntityMetadata) {
  const field = metadata.display.title;
  const title = field ? record.data[field] : undefined;
  return title == null || title === "" ? record.id : displayValue(title);
}

export function BulkActions({
  entity,
  metadata,
  records,
  selected,
  onClear,
  onSuccess,
  authDisabled,
  reload,
  canUpdate,
  canDelete,
}: {
  entity: string;
  metadata: EntityMetadata;
  records: AppRecord[];
  selected: string[];
  onClear: () => void;
  onSuccess: (message: string) => Promise<void>;
  authDisabled: boolean;
  reload: () => void;
  canUpdate: boolean;
  canDelete: boolean;
}) {
  const [field, setField] = useState("");
  const [draft, setDraft] = useState<Record<string, unknown>>({});
  const [cleared, setCleared] = useState(false);
  const [busy, setBusy] = useState(false);
  const [valid, setValid] = useState(true);
  const running = useRef(false);
  const [failure, setFailure] = useState("");
  const fields = bulkFields(metadata);
  const choose = (next: string) => {
    const schema = fields.find((item) => item.name === next)?.schema;
    setField(next);
    // An empty checkbox already shows a value: "no".
    setDraft(schema?.type === "boolean" ? { [next]: false } : {});
    setCleared(false);
    setValid(true);
  };
  const chosen = fields.find((item) => item.name === field);
  const tooMany = selected.length > 100;
  const byId = new Map(records.map((record) => [record.id, record]));

  const send = async (action: "update" | "delete") => {
    if (running.current || tooMany) return;
    const count = selected.length;
    if (
      !window.confirm(
        action === "delete"
          ? `Delete ${count} ${count === 1 ? "record" : "records"}${metadata.trash ? "?" : " permanently?"}`
          : `Set ${field} on ${count} ${count === 1 ? "record" : "records"}?`,
      )
    )
      return;
    const operations: BatchOperation[] = [];
    for (const id of selected) {
      const record = byId.get(id);
      if (!record) continue;
      operations.push(
        action === "delete"
          ? { op: "delete", entity, id, if_match: record.revision }
          : {
              op: "update",
              entity,
              id,
              if_match: record.revision,
              // In a merge patch null means "remove": a null value needs an operation.
              ...(draft[field] === null && !cleared
                ? {
                    json_patch: [
                      { op: "add" as const, path: `/${field}`, value: null },
                    ],
                  }
                : { merge: { [field]: draft[field] ?? null } }),
            },
      );
    }
    setBusy(true);
    running.current = true;
    setFailure("");
    try {
      await batchRecords(operations, { authDisabled });
      await onSuccess(
        action === "delete"
          ? `Deleted ${count} ${count === 1 ? "record" : "records"}.`
          : `Updated ${count} ${count === 1 ? "record" : "records"}.`,
      );
    } catch (error) {
      const apiError = error instanceof ApiError ? error : null;
      if (!apiError || apiError.status >= 500) {
        // A lost answer does not tell whether the server applied the change.
        setFailure(
          `${error instanceof UnreachableError ? error.message : "The server did not answer as expected."} The change may have been applied: reload the list to check.`,
        );
        return;
      }
      const index = Number(apiError.details.index);
      const failedId = Number.isInteger(index) ? selected[index] : undefined;
      const record = failedId ? byId.get(failedId) : undefined;
      const fieldError = apiError.details.errors;
      const fieldMessage =
        typeof fieldError === "string"
          ? fieldError
          : Array.isArray(fieldError)
            ? fieldError
                .map((item) =>
                  object(item) && typeof item.message === "string"
                    ? item.message
                    : typeof item === "string"
                      ? item
                      : "",
                )
                .filter(Boolean)
                .join("; ")
            : object(fieldError) && typeof fieldError[field] === "string"
              ? fieldError[field]
              : null;
      const reason =
        apiError.status === 412
          ? "The record changed. Reload and try again."
          : apiError.status === 409
            ? "Another record refers to it, or already has this value."
            : apiError.status === 403 || apiError.status === 404
              ? "The record is not allowed or is gone."
              : apiError.status === 422
                ? fieldMessage || apiError.title
                : apiError.title;
      setFailure(
        `Nothing was changed. ${record ? `${titleOf(record, metadata)}: ` : ""}${reason}`,
      );
    } finally {
      running.current = false;
      setBusy(false);
    }
  };

  return (
    <section
      className="space-y-2 rounded-lg border bg-card p-3"
      aria-label="Bulk actions"
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className="mr-auto text-sm font-medium">
          {selected.length} selected
        </span>
        {canUpdate && (
          <button
            type="button"
            className={buttonStyle}
            disabled={busy || tooMany || !fields.length}
            onClick={() => {
              setFailure("");
              if (!field) choose(fields[0]?.name ?? "");
            }}
          >
            Set a field
          </button>
        )}
        {canDelete && (
          <button
            type="button"
            className={buttonStyle}
            disabled={busy || tooMany}
            onClick={() => void send("delete")}
          >
            Delete
          </button>
        )}
        <button
          type="button"
          className={buttonStyle}
          disabled={busy}
          onClick={onClear}
        >
          Clear
        </button>
      </div>
      {tooMany && (
        <p className="text-sm text-destructive">
          Select at most 100 records to use bulk actions.
        </p>
      )}
      {field && chosen && (
        <div className="grid gap-2 sm:grid-cols-[minmax(10rem,1fr)_minmax(10rem,2fr)_auto] sm:items-end">
          <SelectField
            label="Field"
            value={field}
            options={fields.map((item) => item.name)}
            onChange={choose}
          />
          <RecordForm
            metadata={{
              ...metadata,
              schema: {
                type: "object",
                properties: { [field]: chosen.schema },
                required: chosen.required ? [field] : [],
              },
            }}
            value={draft}
            onChange={(next) => {
              setCleared(false);
              setDraft(next);
            }}
            onValidity={setValid}
            authDisabled={authDisabled}
          />
          <div className="flex flex-wrap gap-2">
            {!chosen.required && (
              <button
                type="button"
                className={buttonStyle}
                onClick={() => {
                  setCleared(true);
                  setDraft({ [field]: null });
                }}
              >
                Clear the value
              </button>
            )}
            <button
              type="button"
              className={buttonStyle}
              disabled={busy || tooMany || !valid || draft[field] === undefined}
              onClick={() => void send("update")}
            >
              {busy ? "Applying…" : "Apply"}
            </button>
          </div>
        </div>
      )}
      {failure && (
        <div className="flex flex-wrap items-center gap-2" role="alert">
          <span>{failure}</span>
          <button type="button" className={buttonStyle} onClick={reload}>
            Reload
          </button>
        </div>
      )}
    </section>
  );
}
