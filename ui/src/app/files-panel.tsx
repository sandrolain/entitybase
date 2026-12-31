import { useCallback, useEffect, useRef, useState } from "react";
import { buttonStyle } from "../form-controls";
import { ApiError } from "../request";
import type { EntityMetadata } from "./data-api";
import {
  downloadFile,
  formatFileSize,
  isAllowedFileType,
  isPreviewType,
  listFiles,
  type RecordFile,
  removeFile,
  uploadFile,
} from "./files-api";

export function fileProblem(error: unknown) {
  if (!(error instanceof ApiError))
    return error instanceof Error
      ? error.message
      : "Could not complete the file request.";
  return (
    (
      {
        403: "You do not have permission to change or read this file.",
        404: "This record or file could not be found.",
        409: "The file field has changed or reached its file limit. Reload and try again.",
        412: "This record changed since you opened it. Reload before changing files.",
        413: "This file is larger than the allowed size.",
        415: "This file type is not allowed.",
      } as Record<number, string>
    )[error.status] ?? error.title
  );
}

export function FilesPanel({
  entity,
  id,
  metadata,
  canUpdate,
  revision,
  onChanged,
  authDisabled = false,
}: {
  entity: string;
  id: string;
  metadata: EntityMetadata;
  canUpdate: boolean;
  revision: number;
  onChanged: () => void;
  authDisabled?: boolean;
}) {
  const [files, setFiles] = useState<RecordFile[] | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState("");
  const [preview, setPreview] = useState<{
    file: RecordFile;
    url: string;
  } | null>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const refresh = useCallback(async () => {
    try {
      setFiles(await listFiles(entity, id, { authDisabled }));
      setError("");
    } catch (cause) {
      setError(fileProblem(cause));
    }
  }, [entity, id, authDisabled]);
  useEffect(() => {
    void refresh();
  }, [refresh]);
  useEffect(
    () => () => {
      if (preview) URL.revokeObjectURL(preview.url);
    },
    [preview],
  );
  const upload = async (
    field: string,
    input: HTMLInputElement,
    definition: EntityMetadata["files"][number],
  ) => {
    const file = input.files?.[0];
    input.value = "";
    if (!file) return;
    const fieldFiles = (files ?? []).filter((item) => item.field === field);
    const maxSize = definition.max_size;
    if (maxSize > 0 && file.size > maxSize) {
      setError(`Choose a file up to ${formatFileSize(maxSize)}.`);
      return;
    }
    // A browser leaves unknown types empty: the server decides from the content.
    if (file.type && !isAllowedFileType(file.type, definition.content_types)) {
      setError("This file type is not allowed.");
      return;
    }
    if (
      // A field for one file replaces the file it has.
      definition.max_count !== 1 &&
      (fieldFiles.length >= 100 ||
        (definition.max_count > 0 && fieldFiles.length >= definition.max_count))
    ) {
      setError("This file field has reached its file limit.");
      return;
    }
    setBusy(field);
    setError("");
    try {
      await uploadFile(entity, id, field, file, revision, {
        authDisabled,
      });
      await refresh();
      onChanged();
    } catch (cause) {
      setError(fileProblem(cause));
    } finally {
      setBusy("");
    }
  };
  const remove = async (file: RecordFile) => {
    if (!window.confirm(`Delete “${file.name}”?`)) return;
    setBusy(file.id);
    setError("");
    try {
      await removeFile(entity, id, file.field, file.id, revision, {
        authDisabled,
      });
      await refresh();
      onChanged();
    } catch (cause) {
      setError(fileProblem(cause));
    } finally {
      setBusy("");
    }
  };
  const download = async (file: RecordFile) => {
    setBusy(file.id);
    setError("");
    try {
      const blob = await downloadFile(entity, id, file.field, file.id, {
        authDisabled,
      });
      const url = URL.createObjectURL(blob);
      try {
        const anchor = document.createElement("a");
        anchor.href = url;
        anchor.download = file.name;
        document.body.append(anchor);
        anchor.click();
        anchor.remove();
      } finally {
        // Some browsers start reading the address after the click returns.
        setTimeout(() => URL.revokeObjectURL(url), 10_000);
      }
    } catch (cause) {
      setError(fileProblem(cause));
    } finally {
      setBusy("");
    }
  };
  const showPreview = async (file: RecordFile) => {
    if (!isPreviewType(file.content_type)) return;
    try {
      const blob = await downloadFile(entity, id, file.field, file.id, {
        authDisabled,
      });
      if (mounted.current) setPreview({ file, url: URL.createObjectURL(blob) });
    } catch (cause) {
      setError(fileProblem(cause));
    }
  };
  return (
    <section className="space-y-4" aria-label="Record files">
      <h2 className="text-xl font-semibold">Files</h2>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
      {files === null && !error && (
        <p className="text-sm text-muted-foreground">Loading files…</p>
      )}
      {metadata.files.map((definition) => {
        const items = (files ?? []).filter(
          (file) => file.field === definition.field,
        );
        return (
          <div
            key={definition.field}
            className="space-y-2 rounded-lg border bg-card p-4"
          >
            <h3 className="font-medium">{definition.field}</h3>
            <p className="text-xs text-muted-foreground">
              {definition.max_size > 0
                ? `Up to ${formatFileSize(definition.max_size)}`
                : "Size limit set by the server"}
              {definition.max_count > 0
                ? ` · ${definition.max_count} file${definition.max_count === 1 ? "" : "s"} maximum`
                : " · Up to 100 files"}
              {definition.content_types.length
                ? ` · Types: ${definition.content_types.join(", ")}`
                : " · Any file type"}
            </p>
            {items.length ? (
              <ul className="space-y-2">
                {items.map((file) => (
                  <li
                    key={file.id}
                    className="flex flex-wrap items-center gap-2 text-sm"
                  >
                    <span className="min-w-0 flex-1 truncate">
                      {file.name} · {formatFileSize(file.size)} ·{" "}
                      {file.content_type || "unknown type"}
                    </span>
                    {isPreviewType(file.content_type) && (
                      <button
                        className={buttonStyle}
                        type="button"
                        onClick={() => void showPreview(file)}
                      >
                        Preview
                      </button>
                    )}
                    <button
                      className={buttonStyle}
                      type="button"
                      disabled={Boolean(busy)}
                      onClick={() => void download(file)}
                    >
                      Download
                    </button>
                    {canUpdate && (
                      <button
                        className={buttonStyle}
                        type="button"
                        disabled={Boolean(busy)}
                        onClick={() => void remove(file)}
                      >
                        Delete
                      </button>
                    )}
                  </li>
                ))}
              </ul>
            ) : (
              <p className="text-sm text-muted-foreground">No files.</p>
            )}
            {canUpdate && (
              <label className="inline-flex cursor-pointer items-center gap-2 text-sm">
                <span className={buttonStyle}>
                  {busy === definition.field
                    ? "Uploading…"
                    : definition.max_count === 1 && items.length > 0
                      ? "Replace file"
                      : "Upload file"}
                </span>
                <input
                  className="sr-only"
                  type="file"
                  disabled={
                    Boolean(busy) ||
                    (definition.max_count !== 1 &&
                      ((definition.max_count > 0 &&
                        items.length >= definition.max_count) ||
                        items.length >= 100))
                  }
                  accept={definition.content_types.join(",")}
                  onChange={(event) =>
                    void upload(
                      definition.field,
                      event.currentTarget,
                      definition,
                    )
                  }
                />
              </label>
            )}
          </div>
        );
      })}
      {metadata.files.length === 0 && (
        <p className="text-sm text-muted-foreground">
          This entity has no file fields.
        </p>
      )}
      {preview && (
        <div
          role="dialog"
          aria-modal="true"
          aria-label={`Preview ${preview.file.name}`}
          onKeyDown={(event) => {
            if (event.key === "Escape") setPreview(null);
          }}
          className="fixed inset-0 z-50 grid place-items-center bg-black/70 p-6"
        >
          <button
            type="button"
            // biome-ignore lint/a11y/noAutofocus: the dialog has only this control
            autoFocus
            className="absolute right-5 top-5 rounded bg-card px-3 py-2"
            onClick={() => setPreview(null)}
          >
            Close preview
          </button>
          <img
            src={preview.url}
            alt={preview.file.name}
            className="max-h-[85vh] max-w-full object-contain"
          />
        </div>
      )}
    </section>
  );
}
