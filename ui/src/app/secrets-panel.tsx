import { useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useId, useRef, useState } from "react";
import { CopyButton } from "../copy-button";
import { buttonStyle, controlStyle } from "../form-controls";
import { EmptyState, LoadingState } from "../states";
import type { EntityMetadata } from "./data-api";
import {
  getSecrets,
  removeSecret,
  revealSecret,
  type SecretItem,
  type SecretMode,
  secretErrorText,
  setSecret,
} from "./secrets-api";

const REVEAL_MS = 30_000;
const MODE_LABELS: Record<SecretMode, string> = {
  server: "server-side encryption",
  client: "client-side encryption",
};

export interface SecretsPanelProps {
  entity: string;
  id: string;
  metadata: EntityMetadata;
  canUpdate: boolean;
  canReveal: boolean;
  revision: number;
  onChanged: () => void;
  authDisabled: boolean;
}

interface Revealed {
  scope: string;
  field: string;
  value: string;
}

/** Holds at most one revealed value, and only in React state. */
function useRevealed(
  entity: string,
  id: string,
  revision: number,
  authDisabled: boolean,
) {
  const scope = `${entity}/${id}/${revision}`;
  const [revealed, setRevealed] = useState<Revealed | null>(null);
  const [loading, setLoading] = useState<string | null>(null);
  const [failure, setFailure] = useState<{
    field: string;
    text: string;
  } | null>(null);
  const controller = useRef<AbortController | null>(null);

  const hide = useCallback(() => {
    controller.current?.abort();
    controller.current = null;
    setRevealed(null);
    setLoading(null);
    setFailure(null);
  }, []);

  // A new record or revision drops the value and cancels any answer on its way.
  const lastScope = useRef(scope);
  useEffect(() => {
    if (lastScope.current === scope) return;
    lastScope.current = scope;
    hide();
  }, [scope, hide]);

  useEffect(() => hide, [hide]);

  useEffect(() => {
    if (!revealed) return;
    const timer = setTimeout(hide, REVEAL_MS);
    return () => clearTimeout(timer);
  }, [revealed, hide]);

  useEffect(() => {
    const hideWhenHidden = () => {
      if (document.visibilityState === "hidden") hide();
    };
    const sessionEvents = ["admin-session-expired", "admin-access-denied"];
    document.addEventListener("visibilitychange", hideWhenHidden);
    for (const name of sessionEvents) window.addEventListener(name, hide);
    return () => {
      document.removeEventListener("visibilitychange", hideWhenHidden);
      for (const name of sessionEvents) window.removeEventListener(name, hide);
    };
  }, [hide]);

  const show = useCallback(
    async (field: string) => {
      controller.current?.abort();
      const current = new AbortController();
      controller.current = current;
      setRevealed(null);
      setFailure(null);
      setLoading(field);
      try {
        const value = await revealSecret(entity, id, field, {
          authDisabled,
          signal: current.signal,
        });
        if (controller.current === current)
          setRevealed({ scope, field, value });
      } catch (error) {
        if (controller.current === current)
          setFailure({ field, text: secretErrorText(error) });
      } finally {
        if (controller.current === current) {
          controller.current = null;
          setLoading(null);
        }
      }
    },
    [entity, id, scope, authDisabled],
  );

  const shown = revealed?.scope === scope ? revealed : null;
  return { shown, loading, failure, show, hide };
}

export function SecretsPanel({
  entity,
  id,
  metadata,
  canUpdate,
  canReveal,
  revision,
  onChanged,
  authDisabled,
}: SecretsPanelProps) {
  const enabled = metadata.secrets.length > 0;
  const query = useQuery({
    queryKey: ["secrets", entity, id, revision],
    queryFn: ({ signal }) => getSecrets(entity, id, { authDisabled, signal }),
    enabled,
    refetchOnWindowFocus: false,
  });
  const revealed = useRevealed(entity, id, revision, authDisabled);
  if (!enabled) return <EmptyState title="No secret fields" />;

  const changed = () => {
    void query.refetch();
    onChanged();
  };
  const save = async (field: string, value: string) => {
    await setSecret(entity, id, field, revision, value, { authDisabled });
    changed();
  };
  const remove = async (field: string) => {
    await removeSecret(entity, id, field, revision, { authDisabled });
    changed();
  };
  const items = query.data ?? [];

  return (
    <section aria-label="Secrets" className="space-y-3">
      <h2 className="text-base font-semibold">Secrets</h2>
      {query.isPending ? (
        <LoadingState label="Loading secrets…" />
      ) : query.isError ? (
        <div
          className="rounded-lg border border-destructive/40 bg-card p-4"
          role="alert"
        >
          <p className="text-sm">{secretErrorText(query.error)}</p>
          <button
            type="button"
            className={`${buttonStyle} mt-2`}
            onClick={() => void query.refetch()}
          >
            Retry
          </button>
        </div>
      ) : items.length === 0 ? (
        <EmptyState title="No secret fields" />
      ) : (
        <ul className="space-y-3">
          {items.map((item) => (
            <li key={item.field}>
              <SecretField
                item={item}
                maxSize={
                  metadata.secrets.find((s) => s.field === item.field)?.max_size
                }
                canUpdate={canUpdate}
                canReveal={canReveal}
                shown={
                  revealed.shown?.field === item.field
                    ? revealed.shown.value
                    : null
                }
                loading={revealed.loading === item.field}
                failure={
                  revealed.failure?.field === item.field
                    ? revealed.failure.text
                    : null
                }
                onShow={() => void revealed.show(item.field)}
                onHide={revealed.hide}
                onSave={save}
                onRemove={remove}
              />
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}

interface SecretFieldProps {
  item: SecretItem;
  maxSize: number | undefined;
  canUpdate: boolean;
  canReveal: boolean;
  shown: string | null;
  loading: boolean;
  failure: string | null;
  onShow: () => void;
  onHide: () => void;
  onSave: (field: string, value: string) => Promise<void>;
  onRemove: (field: string) => Promise<void>;
}

function SecretField(props: SecretFieldProps) {
  const { item } = props;
  // Client mode, or a value stored by the client, can only be handled by the CLI.
  const clientSide = item.mode === "client" || item.stored_mode === "client";
  const mismatch =
    item.stored_mode !== undefined && item.stored_mode !== item.mode;
  return (
    <article
      aria-label={`Secret ${item.field}`}
      className="space-y-3 rounded-lg border bg-card p-4"
    >
      <header className="flex flex-wrap items-baseline justify-between gap-2">
        <h3 className="font-mono text-sm font-semibold">{item.field}</h3>
        <p className="text-xs text-muted-foreground">
          {item.set ? "Set" : "Not set"} · {MODE_LABELS[item.mode]}
        </p>
      </header>
      {item.set && item.updated_at && (
        <p className="text-sm text-muted-foreground">
          Changed {new Date(item.updated_at).toLocaleString()}
        </p>
      )}
      {mismatch && (
        <p className="rounded-md border p-3 text-sm">{mismatchText(item)}</p>
      )}
      {clientSide ? (
        <ClientBody
          item={item}
          canUpdate={props.canUpdate}
          onRemove={props.onRemove}
        />
      ) : (
        <ServerBody {...props} />
      )}
    </article>
  );
}

function mismatchText(item: SecretItem): string {
  if (item.stored_mode === "client")
    return "This field now uses server-side encryption, but its value was stored with client-side encryption. Only the entitybase secrets commands can open it. Remove it to store a new value here.";
  return "This field now uses client-side encryption, but its value was stored with server-side encryption. It cannot be shown here. Convert it with the entitybase secrets seal command.";
}

function ServerBody({
  item,
  maxSize,
  canUpdate,
  canReveal,
  shown,
  loading,
  failure,
  onShow,
  onHide,
  onSave,
  onRemove,
}: SecretFieldProps) {
  return (
    <div className="space-y-3">
      {canReveal && item.set && (
        <div className="flex flex-wrap items-center gap-2">
          {shown === null && loading ? (
            <button type="button" className={buttonStyle} onClick={onHide}>
              Cancel
            </button>
          ) : shown === null ? (
            <button type="button" className={buttonStyle} onClick={onShow}>
              Show
            </button>
          ) : (
            <>
              <code className="break-all rounded bg-muted px-2 py-1 font-mono text-sm">
                {shown}
              </code>
              <button type="button" className={buttonStyle} onClick={onHide}>
                Hide
              </button>
              <CopyButton value={shown} />
            </>
          )}
        </div>
      )}
      {failure && (
        <p role="alert" className="text-sm text-destructive">
          {failure}
        </p>
      )}
      {canUpdate && (
        <SetSecretForm
          isSet={item.set}
          maxSize={maxSize}
          onSave={(value) => onSave(item.field, value)}
        />
      )}
      {canUpdate && item.set && (
        <RemoveSecret onRemove={() => onRemove(item.field)} />
      )}
    </div>
  );
}

function ClientBody({
  item,
  canUpdate,
  onRemove,
}: {
  item: SecretItem;
  canUpdate: boolean;
  onRemove: (field: string) => Promise<void>;
}) {
  const readers = item.recipients ?? [];
  return (
    <div className="space-y-3">
      <p className="text-sm">
        Values of this field are set and opened only with the{" "}
        <code>entitybase secrets</code> commands.
      </p>
      {item.set && (
        <div className="space-y-1">
          <h4 className="text-xs font-medium text-muted-foreground">Readers</h4>
          {readers.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              No readers are listed.
            </p>
          ) : (
            <ul className="space-y-1">
              {readers.map((reader) => (
                <li key={reader} className="flex flex-wrap items-center gap-2">
                  <code className="break-all font-mono text-xs">{reader}</code>
                  {reader === item.recovery && (
                    <span className="rounded bg-muted px-2 py-0.5 text-xs">
                      Recovery
                    </span>
                  )}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      {canUpdate && item.set && (
        <RemoveSecret onRemove={() => onRemove(item.field)} />
      )}
    </div>
  );
}

function SetSecretForm({
  isSet,
  maxSize,
  onSave,
}: {
  isSet: boolean;
  maxSize: number | undefined;
  onSave: (value: string) => Promise<void>;
}) {
  const inputId = useId();
  const hintId = useId();
  const [draft, setDraft] = useState("");
  const [lines, setLines] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // The server counts UTF-8 bytes, not characters.
  const tooLarge =
    maxSize !== undefined && new TextEncoder().encode(draft).length > maxSize;

  async function save() {
    setBusy(true);
    setError(null);
    try {
      await onSave(draft);
      setDraft("");
      setLines(false);
    } catch (failure) {
      setError(secretErrorText(failure));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form
      className="space-y-2"
      onSubmit={(event) => {
        event.preventDefault();
        void save();
      }}
    >
      <div className="space-y-1">
        <label
          htmlFor={inputId}
          className="text-xs font-medium text-muted-foreground"
        >
          {isSet ? "New value" : "Value"}
        </label>
        {lines ? (
          <textarea
            id={inputId}
            rows={5}
            autoComplete="off"
            spellCheck={false}
            className={`${controlStyle} h-auto font-mono`}
            value={draft}
            aria-invalid={tooLarge}
            aria-describedby={hintId}
            onChange={(event) => setDraft(event.target.value)}
          />
        ) : (
          <input
            id={inputId}
            type="password"
            autoComplete="new-password"
            spellCheck={false}
            className={controlStyle}
            value={draft}
            aria-invalid={tooLarge}
            aria-describedby={hintId}
            onChange={(event) => setDraft(event.target.value)}
            onPaste={(event) => {
              // A one-line input would drop the line breaks of a key without a word.
              const text = event.clipboardData.getData("text");
              if (!/[\r\n]/.test(text.trimEnd())) return;
              event.preventDefault();
              setDraft(text);
              setLines(true);
            }}
          />
        )}
        <label className="flex items-center gap-2 text-xs text-muted-foreground">
          <input
            type="checkbox"
            checked={lines}
            onChange={(event) => setLines(event.target.checked)}
          />
          Several lines (the text is visible while you type)
        </label>
        <p id={hintId} className="text-xs text-muted-foreground">
          {tooLarge
            ? `The value is larger than ${maxSize} bytes.`
            : maxSize !== undefined
              ? `Up to ${maxSize} bytes.`
              : ""}
        </p>
      </div>
      <button
        type="submit"
        className={buttonStyle}
        disabled={busy || draft === "" || tooLarge}
      >
        {isSet ? "Replace value" : "Set value"}
      </button>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </form>
  );
}

function RemoveSecret({ onRemove }: { onRemove: () => Promise<void> }) {
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  async function remove() {
    setBusy(true);
    setError(null);
    try {
      await onRemove();
      setConfirming(false);
    } catch (failure) {
      setError(secretErrorText(failure));
    } finally {
      setBusy(false);
    }
  }

  if (!confirming)
    return (
      <button
        type="button"
        className={buttonStyle}
        onClick={() => setConfirming(true)}
      >
        Remove
      </button>
    );
  return (
    <div className="space-y-2">
      <p className="text-sm">Remove this value? It cannot be undone.</p>
      <div className="flex flex-wrap gap-2">
        <button
          type="button"
          className={buttonStyle}
          disabled={busy}
          onClick={() => void remove()}
        >
          Confirm remove
        </button>
        <button
          type="button"
          className={buttonStyle}
          onClick={() => setConfirming(false)}
        >
          Cancel
        </button>
      </div>
      {error && (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
