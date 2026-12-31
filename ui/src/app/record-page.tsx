import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker, useNavigate } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { buttonStyle } from "../form-controls";
import { keepsNumbers, OLD_BROWSER } from "../json";
import { ApiError } from "../request";
import { ErrorState, LoadingState } from "../states";
import { getEntityMetadata, getRecordPermissions } from "./data-api";
import { RecordExtras } from "./record-extras";
import { RecordForm } from "./record-form";
import { diffRecord, mergeConflict } from "./record-patch";
import {
  createRecord,
  deleteRecord,
  getRecord,
  patchRecord,
} from "./records-api";

const empty: Record<string, unknown> = {};
type Conflict = {
  original: Record<string, unknown>;
  theirs: Record<string, unknown>;
  yours: Record<string, unknown>;
  paths: string[];
};
const parts = (path: string) =>
  path
    .split("/")
    .slice(1)
    .map((part) => part.replaceAll("~1", "/").replaceAll("~0", "~"));
function valueAt(value: Record<string, unknown>, path: string): unknown {
  let current: unknown = value;
  for (const part of parts(path))
    current =
      current && typeof current === "object"
        ? (current as Record<string, unknown>)[part]
        : undefined;
  return current;
}
function existsAt(value: Record<string, unknown>, path: string) {
  const keys = parts(path);
  let current: unknown = value;
  for (const key of keys) {
    if (!current || typeof current !== "object" || !Object.hasOwn(current, key))
      return false;
    current = (current as Record<string, unknown>)[key];
  }
  return true;
}
function cloneValue<T>(value: T): T {
  if (
    !value ||
    typeof value !== "object" ||
    (JSON as unknown as { isRawJSON?: (item: unknown) => boolean }).isRawJSON?.(
      value,
    )
  )
    return value;
  if (Array.isArray(value)) return value.map(cloneValue) as T;
  return Object.fromEntries(
    Object.entries(value).map(([key, item]) => [key, cloneValue(item)]),
  ) as T;
}
function setAt(
  value: Record<string, unknown>,
  path: string,
  selected: unknown,
  exists: boolean,
) {
  const keys = parts(path);
  const next = cloneValue(value);
  let target = next;
  for (const key of keys.slice(0, -1)) {
    if (!target[key] || typeof target[key] !== "object") target[key] = {};
    target = target[key] as Record<string, unknown>;
  }
  const lastKey = keys.at(-1);
  if (lastKey === undefined) return next;
  if (exists) target[lastKey] = selected;
  else delete target[lastKey];
  return next;
}

export function RecordPage({
  entity,
  id,
  authDisabled = false,
}: {
  entity: string;
  id?: string;
  authDisabled?: boolean;
}) {
  const navigate = useNavigate();
  const client = useQueryClient();
  const isNew = id === undefined || id === "new";
  const recordId = id ?? "";
  const apiOptions = { authDisabled };
  const metadataQuery = useQuery({
    queryKey: ["app", "metadata", entity],
    queryFn: () => getEntityMetadata(entity, apiOptions),
  });
  const recordQuery = useQuery({
    queryKey: ["app", "record", entity, id],
    queryFn: () => getRecord(entity, recordId, apiOptions),
    enabled: !isNew,
  });
  const permissionsQuery = useQuery({
    queryKey: ["app", "permissions", entity, id],
    queryFn: () => getRecordPermissions(entity, recordId, apiOptions),
    enabled: !isNew,
  });
  const record = recordQuery.data;
  const metadata = metadataQuery.data;
  const canEdit =
    keepsNumbers &&
    (isNew
      ? metadata?.operations.includes("create")
      : permissionsQuery.data?.operations.update);
  const [draft, setDraft] = useState<Record<string, unknown> | null>(null);
  const [base, setBase] = useState<Record<string, unknown> | null>(null);
  const [revision, setRevision] = useState<number | null>(null);
  const [valid, setValid] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({});
  const [conflict, setConflict] = useState<Conflict | null>(null);
  const initial = isNew ? empty : (record?.data ?? empty);
  const current = draft ?? initial;
  const dirty =
    draft !== null && JSON.stringify(draft) !== JSON.stringify(base ?? initial);
  // Set right before leaving on purpose: the state is not updated yet then.
  const leaving = useRef(false);
  useBlocker({
    shouldBlockFn: () =>
      !leaving.current &&
      !window.confirm(
        "Leave this page? Your unsaved record changes will be lost.",
      ),
    enableBeforeUnload: true,
    disabled: !dirty,
  });

  if (
    metadataQuery.isPending ||
    (!isNew && (recordQuery.isPending || permissionsQuery.isPending))
  )
    return <LoadingState label="Loading record…" />;
  // A failed refresh keeps the page, and any edit, on screen.
  if (metadataQuery.error && !metadata)
    return (
      <ErrorState
        title="Could not load entity details"
        error={metadataQuery.error}
        retry={() => void metadataQuery.refetch()}
      />
    );
  if (!isNew && recordQuery.error && !record)
    return (
      <ErrorState
        title="Could not load record"
        error={recordQuery.error}
        retry={() => void recordQuery.refetch()}
      />
    );
  if (!isNew && permissionsQuery.error && !permissionsQuery.data)
    return (
      <ErrorState
        title="Could not check record permissions"
        error={permissionsQuery.error}
        retry={() => void permissionsQuery.refetch()}
      />
    );
  if (!metadata || (isNew && !canEdit))
    return (
      <section role="alert" className="rounded-lg border p-4 text-sm">
        You cannot create records here.
      </section>
    );
  const changeDraft = (value: Record<string, unknown>) => {
    if (draft === null && !isNew && record) {
      setBase(record.data);
      setRevision(record.revision);
    }
    setDraft(value);
  };
  const refreshAfterExtra = async () => {
    try {
      const latest = await getRecord(entity, recordId, apiOptions);
      if (draft !== null && base !== null) {
        // While a conflict is open, the draft holds their values: start again
        // from what the user wrote.
        const open = conflict?.paths.length ? conflict : null;
        const original = open?.original ?? base;
        const yours = open?.yours ?? draft;
        const result = mergeConflict(original, latest.data, yours);
        setConflict(
          result.conflicts.length
            ? {
                original,
                theirs: latest.data,
                yours,
                paths: result.conflicts,
              }
            : null,
        );
        setDraft(result.merged);
        setBase(latest.data);
        setRevision(latest.revision);
        if (result.conflicts.length)
          setError(
            `This record changed elsewhere. ${result.conflicts.length} field${result.conflicts.length === 1 ? " is" : "s are"} left to resolve.`,
          );
        else setError("");
      } else {
        setBase(null);
        setRevision(null);
      }
      await recordQuery.refetch();
    } catch {
      setError("The latest record version could not be loaded.");
    }
  };
  const save = async () => {
    if (busy || !valid || conflict?.paths.length || (!isNew && !dirty)) return;
    setBusy(true);
    setError("");
    setFieldErrors({});
    try {
      if (isNew) {
        const answer = await createRecord(entity, current, apiOptions);
        const returned =
          answer && typeof answer === "object" && "id" in answer
            ? String(answer.id)
            : "";
        setDraft(null);
        setBase(null);
        setRevision(null);
        leaving.current = true;
        await client.invalidateQueries({
          queryKey: ["app", "records", entity],
        });
        if (returned)
          await navigate({
            to: "/e/$entity/$id",
            params: { entity, id: returned },
          });
        else await navigate({ to: "/e/$entity", params: { entity } });
      } else if (record) {
        const ops = diffRecord(base ?? initial, current);
        if (!ops.length) return;
        await patchRecord(
          entity,
          recordId,
          revision ?? record.revision,
          ops,
          apiOptions,
        );
        setDraft(null);
        setBase(null);
        setRevision(null);
        setConflict(null);
        await Promise.all([recordQuery.refetch(), permissionsQuery.refetch()]);
        await client.invalidateQueries({
          queryKey: ["app", "records", entity],
        });
      }
    } catch (caught) {
      if (caught instanceof ApiError && caught.status === 412 && !isNew) {
        try {
          const theirs = await getRecord(entity, recordId, apiOptions);
          const original = base ?? initial;
          const yours = current;
          const result = mergeConflict(original, theirs.data, yours);
          setConflict({
            original,
            theirs: theirs.data,
            yours,
            paths: result.conflicts,
          });
          setDraft(result.merged);
          setBase(theirs.data);
          setRevision(theirs.revision);
          setError(
            result.conflicts.length
              ? `This record changed elsewhere. ${result.conflicts.length} field${result.conflicts.length === 1 ? " is" : "s are"} left to resolve.`
              : "",
          );
        } catch {
          setError(
            "The record changed, but the latest version could not be loaded.",
          );
        }
      } else if (caught instanceof ApiError && caught.status === 422) {
        const errors = caught.details.errors;
        const mapped: Record<string, string> = {};
        if (Array.isArray(errors)) {
          for (const item of errors)
            if (
              item &&
              typeof item === "object" &&
              "path" in item &&
              typeof item.path === "string" &&
              "message" in item
            )
              mapped[item.path] = String(item.message);
        } else if (errors && typeof errors === "object") {
          for (const [path, message] of Object.entries(errors))
            if (path) mapped[path] = String(message);
        }
        setFieldErrors(mapped);
        setError(
          Object.entries(mapped)
            .map(([path, message]) => `${path}: ${message}`)
            .join("\n") || caught.title,
        );
      } else if (caught instanceof ApiError && caught.status === 403)
        setError("You do not have permission to change this record.");
      else if (caught instanceof ApiError && caught.status === 404)
        setError("This record could not be found.");
      else if (caught instanceof ApiError && caught.status === 409)
        setError("This change conflicts with the current record.");
      else
        setError(
          caught instanceof Error
            ? caught.message
            : "Could not save this record.",
        );
    } finally {
      setBusy(false);
    }
  };
  const remove = async () => {
    if (
      busy ||
      !record ||
      !window.confirm(
        `Delete this record${metadata.trash ? "? It will move to trash." : "? This cannot be undone."}`,
      )
    )
      return;
    setBusy(true);
    try {
      await deleteRecord(entity, recordId, record.revision, apiOptions);
      setDraft(null);
      setBase(null);
      leaving.current = true;
      await client.invalidateQueries({ queryKey: ["app", "records", entity] });
      await navigate({ to: "/e/$entity", params: { entity } });
    } catch (caught) {
      setError(
        caught instanceof ApiError && caught.status === 403
          ? "You do not have permission to delete this record."
          : caught instanceof ApiError && caught.status === 412
            ? "This record changed elsewhere. Reload the page, then delete it."
            : caught instanceof ApiError && caught.status === 404
              ? "This record could not be found."
              : caught instanceof ApiError && caught.status === 409
                ? "This change conflicts with the current record."
                : caught instanceof Error
                  ? caught.message
                  : "Could not delete this record.",
      );
    } finally {
      setBusy(false);
    }
  };
  const titleField = metadata.display.title;
  const title = titleField && record ? record.data[titleField] : undefined;
  return (
    <section className="space-y-5">
      <div className="space-y-2">
        <Link
          to="/e/$entity"
          params={{ entity }}
          className="text-sm text-primary underline"
        >
          ← {metadata.label || entity}
        </Link>
        <div>
          <h2 className="text-xl font-semibold">
            {isNew
              ? `New record in ${metadata.label || entity}`
              : typeof title === "string" && title
                ? title
                : `Record ${recordId}`}
          </h2>
          {!isNew && record && (
            <>
              <p className="text-sm text-muted-foreground">{recordId}</p>
              <p className="text-xs text-muted-foreground">
                Created {formatWhen(record.created_at)} · Updated{" "}
                {formatWhen(record.updated_at)}
              </p>
            </>
          )}
        </div>
      </div>
      <RecordForm
        metadata={metadata}
        value={current}
        onChange={changeDraft}
        errors={fieldErrors}
        readOnly={!canEdit}
        authDisabled={authDisabled}
        onValidity={setValid}
      />
      {error && (
        <p
          role="alert"
          className="whitespace-pre-line rounded border border-destructive/40 p-3 text-sm"
        >
          {error}
        </p>
      )}
      {conflict && (
        <ConflictView
          conflict={conflict}
          onChoose={(path, theirs) => {
            const selected = valueAt(
              theirs ? conflict.theirs : conflict.yours,
              path,
            );
            const source = theirs ? conflict.theirs : conflict.yours;
            const next = setAt(
              draft ?? {},
              path,
              selected,
              existsAt(source, path),
            );
            setDraft(next);
            const paths = conflict.paths.filter((item) => item !== path);
            setConflict({ ...conflict, paths });
            setError(
              paths.length
                ? `This record changed elsewhere. ${paths.length} field${paths.length === 1 ? " is" : "s are"} left to resolve.`
                : "",
            );
          }}
        />
      )}
      {!keepsNumbers && <p className="text-sm">{OLD_BROWSER}</p>}
      <div className="flex gap-2">
        {canEdit && (
          <button
            className={buttonStyle}
            type="button"
            disabled={
              busy ||
              !valid ||
              Boolean(conflict?.paths.length) ||
              (!isNew && !dirty)
            }
            onClick={() => void save()}
          >
            {busy ? "Saving…" : isNew ? "Create record" : "Save changes"}
          </button>
        )}
        {!isNew && permissionsQuery.data?.operations.delete && (
          <button
            className={buttonStyle}
            type="button"
            disabled={busy}
            onClick={() => void remove()}
          >
            Delete record
          </button>
        )}
      </div>
      {!isNew && record && permissionsQuery.data && (
        <RecordExtras
          entity={entity}
          id={recordId}
          metadata={metadata}
          permissions={permissionsQuery.data}
          revision={revision ?? record.revision}
          authDisabled={authDisabled}
          onChanged={() => void refreshAfterExtra()}
        />
      )}
    </section>
  );
}

function ConflictView({
  conflict,
  onChoose,
}: {
  conflict: Conflict;
  onChoose: (path: string, theirs: boolean) => void;
}) {
  if (!conflict.paths.length)
    return (
      <p role="status" className="rounded border p-3 text-sm">
        Your changes were merged with the latest version. Check them, then save.
      </p>
    );
  return (
    <div className="space-y-3 rounded border border-destructive/40 p-3">
      <h3 className="font-medium">
        Resolve changed fields ({conflict.paths.length} left)
      </h3>
      {conflict.paths.map((path) => (
        <fieldset key={path} className="space-y-2 border-t pt-2">
          <legend className="text-sm font-medium">{path}</legend>
          <p className="text-xs text-muted-foreground">
            Original: {show(valueAt(conflict.original, path))}
          </p>
          <label className="flex gap-2 text-sm">
            <input
              type="radio"
              name={path}
              onChange={() => onChoose(path, true)}
            />
            Theirs: {show(valueAt(conflict.theirs, path))}
          </label>
          <label className="flex gap-2 text-sm">
            <input
              type="radio"
              name={path}
              onChange={() => onChoose(path, false)}
            />
            Yours: {show(valueAt(conflict.yours, path))}
          </label>
        </fieldset>
      ))}
    </div>
  );
}
const formatWhen = (value: string) => new Date(value).toLocaleString();
const show = (value: unknown) =>
  value === undefined ? "(absent)" : JSON.stringify(value);
