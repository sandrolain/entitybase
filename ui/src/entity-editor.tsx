import { useQuery, useQueryClient } from "@tanstack/react-query";
import { Link, useBlocker, useNavigate } from "@tanstack/react-router";
import { useEffect, useMemo, useRef, useState } from "react";
import { ApiError, apiGetEntities, apiGetEntity, isEntityName } from "./api";
import type { AppConfig } from "./config";
import { CopyButton } from "./copy-button";
import { type Draft, readDraft, removeDraft, writeDraft } from "./drafts";
import { commandStyle } from "./entities";
import { entityNameError, offsetInText } from "./field-model";
import { brokenReferences } from "./field-references";
import { FieldsEditor } from "./fields-editor";
import { buttonStyle } from "./form-controls";
import { keepsNumbers, parseJson } from "./json";
import {
  formatJson,
  isJsonObject,
  type JsonObject,
  type JsonPath,
} from "./json-document";
import { JsonEditor, type JsonEditorHandle } from "./json-editor";
import {
  findJsonProblem,
  type JsonProblem,
  linePosition,
} from "./json-problem";
import { usePublishPermission } from "./permissions";
import { compact, type Published } from "./publish-api";
import { Review } from "./review";
import { EmptyState, ErrorState, LoadingState } from "./states";
import { useTextHistory } from "./text-history";
import { usePublishing } from "./use-publishing";

const MAX_BYTES = 256 * 1024;
const VIEWS = ["fields", "json", "review"] as const;
const VIEW_NAMES = { fields: "Fields", json: "JSON", review: "Review" };
const NEW_DEFINITION = formatJson({
  name: "",
  schema: { type: "object", properties: {} },
});

export function definitionProblem(text: string): JsonProblem | null {
  const problem = findJsonProblem(text);
  if (problem) return problem;
  if (!isJsonObject(parseJson(text)))
    return { message: "The definition must be an object", offset: 0 };
  const size = (value: string) => new TextEncoder().encode(value).length;
  if (size(text) > MAX_BYTES && size(compact(text)) > MAX_BYTES)
    return { message: "The definition is larger than 256 KiB", offset: 0 };
  return null;
}

export function EntityEditorPage({
  config,
  name = null,
  initialView,
}: {
  config: AppConfig;
  name?: string | null;
  initialView?: "review";
}) {
  const permission = usePublishPermission(config);
  if (!keepsNumbers)
    return (
      <EmptyState
        title="This browser cannot edit definitions"
        description="It would round large numbers without telling you. Update the browser, or use the CLI or the admin API."
      />
    );
  if (permission.status === "pending")
    return <LoadingState label="Checking permissions…" />;
  if (permission.status === "error")
    return (
      <ErrorState
        title="Could not check your permissions"
        error={permission.error}
        retry={permission.retry}
      />
    );
  if (permission.status === "denied")
    return (
      <EmptyState
        title="Editing is not available"
        description="Editing is turned off on this server, or your account cannot publish definitions."
      />
    );
  const { subject } = permission;
  if (name === null)
    return (
      <Workspace
        key="new"
        config={config}
        subject={subject}
        entity={null}
        current={{ text: NEW_DEFINITION, version: 0 }}
        initialView={initialView}
      />
    );
  if (!isEntityName(name)) return <EmptyState title="Entity not found" />;
  return (
    <PublishedEntity key={name} {...{ config, subject, name, initialView }} />
  );
}

function PublishedEntity({
  config,
  subject,
  name,
  initialView,
}: {
  config: AppConfig;
  subject: string;
  name: string;
  initialView?: "review";
}) {
  const query = useQuery({
    queryKey: ["entity", name],
    queryFn: ({ signal }) =>
      apiGetEntity(name, {
        fetcher: fetch,
        signal,
        authDisabled: config.auth_disabled,
      }),
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  if (query.error instanceof ApiError && query.error.status === 404)
    return <EmptyState title="Entity not found" />;
  if (query.error)
    return (
      <ErrorState
        title="Could not load entity"
        error={query.error}
        retry={() => void query.refetch()}
      />
    );
  // Editing must start from the current version, not from a cached one.
  if (!query.data || !query.isFetchedAfterMount)
    return <LoadingState label="Loading entity…" />;
  return (
    <Workspace
      config={config}
      subject={subject}
      entity={name}
      current={{
        text: formatJson(query.data.definition),
        version: query.data.version,
      }}
      initialView={initialView}
    />
  );
}

interface WorkspaceProps {
  config: AppConfig;
  subject: string;
  entity: string | null;
  current: Published;
  initialView?: "review";
}

function Workspace(props: WorkspaceProps) {
  const { subject, entity } = props;
  const [current, setCurrent] = useState(props.current);
  const [draft, setDraft] = useState(() => {
    const saved = readDraft(subject, entity);
    return saved && saved.text !== current.text ? saved : null;
  });
  const [restored, setRestored] = useState(props.initialView === "review");
  if (draft && !restored)
    return (
      <DraftChoice
        draft={draft}
        version={current.version}
        restore={() => setRestored(true)}
        discard={() => {
          removeDraft(subject, entity);
          setDraft(null);
        }}
      />
    );
  return (
    <DefinitionEditor
      config={props.config}
      subject={subject}
      entity={entity}
      current={current}
      draft={draft}
      initialView={props.initialView}
      onCurrent={setCurrent}
    />
  );
}

function DraftChoice({
  draft,
  version,
  restore,
  discard,
}: {
  draft: Draft;
  version: number;
  restore: () => void;
  discard: () => void;
}) {
  return (
    <section
      aria-labelledby="draft-heading"
      className="space-y-3 rounded-lg border bg-card p-5"
    >
      <h2 id="draft-heading" className="font-semibold">
        You have an unpublished draft
      </h2>
      <p className="text-sm text-muted-foreground">
        Last changed on{" "}
        <time dateTime={draft.savedAt}>
          {new Date(draft.savedAt).toLocaleString()}
        </time>
        .
        {draft.base !== version &&
          ` It started from version ${draft.base}, and version ${version} has been published since.`}
      </p>
      <div className="flex flex-wrap gap-2">
        <button type="button" className={commandStyle} onClick={restore}>
          Continue with the draft
        </button>
        <button type="button" className={buttonStyle} onClick={discard}>
          Delete the draft
        </button>
      </div>
    </section>
  );
}

function DefinitionEditor({
  config,
  subject,
  entity,
  current,
  draft,
  initialView,
  onCurrent,
}: WorkspaceProps & {
  draft: Draft | null;
  initialView?: "review";
  onCurrent: (current: Published) => void;
}) {
  const history = useTextHistory({
    text: draft?.text ?? current.text,
    base: draft?.base ?? current.version,
    caret: 0,
  });
  const { text, base } = history;
  // Relations point to these entities, and their rules can use our fields.
  const { data: published } = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({
        fetcher: fetch,
        signal,
        authDisabled: config.auth_disabled,
      }),
  });
  const entities = useMemo(
    () => published?.filter((item) => item.status === "active") ?? null,
    [published],
  );
  const editor = useRef<JsonEditorHandle>(null);
  const [stored, setStored] = useState(true);
  const problem = useMemo(() => definitionProblem(text), [text]);
  const dirty = text !== current.text;
  const definition = useMemo(
    () => (problem ? null : (parseJson(text) as JsonObject)),
    [problem, text],
  );
  const [view, setView] = useState<(typeof VIEWS)[number]>(
    problem ? "json" : (initialView ?? "fields"),
  );
  const queryClient = useQueryClient();
  const navigate = useNavigate();
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);
  const written = definition?.name;
  const name = entity ?? (typeof written === "string" ? written : "");
  const publishing = usePublishing({
    entity,
    name,
    text,
    base,
    request: { fetcher: fetch, authDisabled: config.auth_disabled },
    onCurrent,
    onForbidden: () =>
      void queryClient.invalidateQueries({ queryKey: ["caller"] }),
    onPublished: (version, { name, text, invalid }) => {
      // A newer draft can exist, if this page was left during the publication.
      if (readDraft(subject, entity)?.text === text)
        removeDraft(subject, entity);
      // Removed rather than refreshed, so that no page shows the old version.
      queryClient.removeQueries({ queryKey: ["entity", name] });
      queryClient.removeQueries({ queryKey: ["invalid-records", name] });
      void queryClient.invalidateQueries({ queryKey: ["entities"] });
      // Whoever left the page meanwhile must stay where they are.
      if (!mounted.current) return;
      void navigate({
        to: "/entities/$name",
        params: { name },
        state: { published: { version, invalid } },
        ignoreBlocker: true,
      });
    },
  });
  // While the server works, the text it received must stay on the page.
  const locked = publishing.busy === "publish" || publishing.busy === "read";
  let obstacle: string | null = null;
  if (entity !== null) {
    if (written !== entity)
      obstacle = `The name must stay ${entity}. To rename an entity, create a new one.`;
  } else {
    const wrong = entityNameError(name);
    if (wrong) obstacle = `The entity needs a name. ${wrong}.`;
    else if (published?.some((item) => item.name === name))
      obstacle = `An entity named ${name} already exists. Choose another name.`;
  }
  // Where to put the caret once the JSON view is on screen.
  const [target, setTarget] = useState<number | null>(null);
  useEffect(() => {
    if (view !== "json" || target === null) return;
    editor.current?.show(target);
    setTarget(null);
  }, [view, target]);
  const openJson = (path: JsonPath) => {
    setView("json");
    setTarget(offsetInText(text, definition, path));
  };
  useEffect(() => {
    if (dirty)
      setStored(
        writeDraft(subject, entity, {
          text,
          base,
          savedAt: new Date().toISOString(),
        }),
      );
    else {
      removeDraft(subject, entity);
      setStored(true);
    }
  }, [subject, entity, text, base, dirty]);
  useBlocker({
    shouldBlockFn: () =>
      !window.confirm(
        stored
          ? "Leave the editor? Your changes are not published. The draft stays in this tab until you sign out or close it."
          : "Leave the editor? Your changes are not published and will be lost.",
      ),
    enableBeforeUnload: true,
    disabled: !dirty,
  });
  const position = problem && linePosition(text, problem.offset);
  return (
    <section className="space-y-4">
      <div className="flex min-h-9 flex-wrap items-center justify-between gap-3">
        <Link
          to={entity === null ? "/entities" : "/entities/$name"}
          params={{ name: entity ?? "" }}
          className="text-sm font-medium text-primary underline-offset-4 hover:underline"
        >
          ← {entity ?? "All entities"}
        </Link>
        <CopyButton value={text} label="Copy definition" />
      </div>
      {base !== current.version && (
        <p
          role="status"
          className="rounded-lg border border-destructive/40 bg-card p-4 text-sm"
        >
          This draft started from version {base}, but version {current.version}{" "}
          is now published. Compare them before you publish.
        </p>
      )}
      {!stored && (
        <p
          role="alert"
          className="rounded-lg border border-destructive/40 bg-card p-4 text-sm"
        >
          This browser could not save the draft. Copy the definition before you
          leave the page.
        </p>
      )}
      <div className="flex flex-wrap gap-2">
        {/* biome-ignore lint/a11y/useSemanticElements: a fieldset would add a form group. */}
        <div role="group" aria-label="View" className="mr-2 flex gap-1">
          {VIEWS.map((item) => (
            <button
              key={item}
              type="button"
              aria-pressed={view === item}
              disabled={locked || (item !== "json" && problem !== null)}
              onClick={() => setView(item)}
              className={`${buttonStyle} aria-pressed:border-primary aria-pressed:text-primary`}
            >
              {VIEW_NAMES[item]}
            </button>
          ))}
        </div>
        <button
          type="button"
          className={buttonStyle}
          disabled={locked || !history.canUndo}
          onClick={history.undo}
        >
          Undo
        </button>
        <button
          type="button"
          className={buttonStyle}
          disabled={locked || !history.canRedo}
          onClick={history.redo}
        >
          Redo
        </button>
        <button
          type="button"
          className={buttonStyle}
          disabled={locked || problem !== null}
          onClick={() =>
            history.change({
              text: formatJson(parseJson(text)),
              base,
              caret: 0,
            })
          }
        >
          Format
        </button>
        <button
          type="button"
          className={buttonStyle}
          disabled={locked || !dirty}
          onClick={() =>
            history.change({
              text: current.text,
              base: current.version,
              caret: 0,
            })
          }
        >
          Discard changes
        </button>
      </div>
      {view === "json" ? (
        <JsonEditor
          ref={editor}
          label="Definition"
          value={text}
          caret={history.caret}
          moves={history.moves}
          invalid={problem !== null}
          describedBy="definition-status"
          onChange={(next, caret, typing) =>
            history.change({ text: next, base, caret }, typing)
          }
          undo={history.undo}
          redo={history.redo}
        />
      ) : definition === null ? (
        <EmptyState
          title="The JSON has an error"
          description="Fix it in the JSON view to continue."
        />
      ) : view === "fields" ? (
        <FieldsEditor
          definition={definition}
          entities={entities}
          isNew={entity === null}
          onChange={(next, typing) =>
            history.change({ text: formatJson(next), base, caret: 0 }, typing)
          }
          openJson={openJson}
        />
      ) : (
        <Review
          name={name}
          text={text}
          base={base}
          current={current}
          obstacle={obstacle}
          warning={
            brokenReferences(definition, entities ?? []).length > 0
              ? "Some parts use fields that do not exist. The Fields view lists them."
              : null
          }
          publishing={publishing}
          rebase={() =>
            history.change({ text, base: current.version, caret: 0 })
          }
        />
      )}
      <div className="flex min-h-9 flex-wrap items-center gap-3 text-sm">
        <p
          id="definition-status"
          role="status"
          className={problem ? "text-destructive" : "text-muted-foreground"}
        >
          {problem && position
            ? `Line ${position.line}, column ${position.column}: ${problem.message}.`
            : dirty
              ? "Valid JSON. Your changes are not published."
              : "No changes."}
        </p>
        {problem && (
          <button
            type="button"
            className={buttonStyle}
            onClick={() => {
              setView("json");
              setTarget(problem.offset);
            }}
          >
            Go to error
          </button>
        )}
      </div>
    </section>
  );
}
