import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, UnreachableError } from "./api";
import { CopyButton } from "./copy-button";
import { commandStyle } from "./entities";
import { buttonStyle, TextField } from "./form-controls";
import {
  type Findings,
  layout,
  needsForce,
  type Published,
  readFindings,
  type Violation,
} from "./publish-api";
import { diffLines, withContext } from "./text-diff";
import type { Outcome, Publishing } from "./use-publishing";

interface Props {
  name: string;
  text: string;
  base: number;
  /** The published definition; version 0 when the entity is new. */
  current: Published;
  /** Why the definition cannot be sent at all. */
  obstacle: string | null;
  /** Something to look at that the server does not refuse. */
  warning: string | null;
  publishing: Publishing;
  /** Accepts the published version as the one to replace. */
  rebase: () => void;
}

export function Review(props: Props) {
  const { name, text, base, current, publishing } = props;
  const { busy, checked, outcome } = publishing;
  const isNew = current.version === 0;
  const next = useMemo(() => layout(text), [text]);
  const before = isNew ? "" : current.text;
  const unchanged = next === before;
  const overtaken = base !== current.version;
  const obstacle =
    props.obstacle ??
    (unchanged
      ? "There is nothing to publish: this is the published definition."
      : null);
  const blocked =
    obstacle !== null ||
    overtaken ||
    busy !== null ||
    outcome?.kind === "unknown";
  return (
    <div className="space-y-5">
      <section aria-labelledby="changes-heading" className="space-y-3">
        <h2 id="changes-heading" className="text-sm font-semibold">
          {isNew
            ? "New entity"
            : `Changes from version ${current.version}, now published`}
        </h2>
        {!unchanged && <Changes before={before} after={next} />}
        {!isNew && (
          <p className="text-sm text-muted-foreground">
            If you keep the definition in a repository, update it there too.
            Otherwise the next <code>entitybase apply</code> replaces this
            change.
          </p>
        )}
        {!isNew && <CopyButton value={text} label="Copy definition" />}
      </section>
      {obstacle && <p className="text-sm">{obstacle}</p>}
      {overtaken && !unchanged && (
        <Box>
          <p>
            Your draft started from version {base}. Publishing it now would undo
            every change of version {current.version} that is shown above as
            removed.
          </p>
          <button
            type="button"
            className={buttonStyle}
            disabled={busy !== null}
            onClick={props.rebase}
          >
            Replace version {current.version} with my draft
          </button>
        </Box>
      )}
      {props.warning && <Box>{props.warning}</Box>}
      <section aria-label="Check and publish" className="space-y-4">
        <div className="space-y-2">
          <button
            type="button"
            className={checked ? buttonStyle : commandStyle}
            disabled={blocked}
            onClick={publishing.check}
          >
            {busy === "check" ? "Checking…" : "Check"}
          </button>
          <p className="text-xs text-muted-foreground">
            Asks the server to try this definition on the existing records. It
            publishes nothing.
          </p>
        </div>
        <Result {...props} />
        {checked && !blocked && (
          <Publish
            key={text}
            name={name}
            version={current.version + 1}
            findings={checked}
            blocksData={!isNew}
            publish={publishing.publish}
          />
        )}
        {(busy === "publish" || busy === "read") && (
          <p role="status" className="text-sm">
            {busy === "publish"
              ? "Publishing… Do not close this page."
              : "Reading what is published…"}
          </p>
        )}
      </section>
    </div>
  );
}

function Box({
  children,
  alert = false,
}: {
  children: ReactNode;
  alert?: boolean;
}) {
  return (
    <div
      role={alert ? "alert" : undefined}
      className="space-y-3 rounded-lg border border-destructive/40 bg-card p-4 text-sm"
    >
      {children}
    </div>
  );
}

/** More lines than this would make the page slow. */
const MAX_LINES = 3000;
const SIGNS = { same: " ", added: "+", removed: "-" };
const COLORS = {
  same: "",
  added: "bg-code-string/15",
  removed: "bg-destructive/15",
};

function Changes({ before, after }: { before: string; after: string }) {
  const parts = useMemo(
    () => withContext(diffLines(before, after)),
    [before, after],
  );
  const hidden = parts.length - MAX_LINES;
  return (
    <section
      aria-label="Changes"
      // biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard access is needed to scroll long changes.
      tabIndex={0}
      className="max-h-[50vh] overflow-auto rounded-lg border bg-card py-3 text-xs leading-5 focus-visible:ring-2 focus-visible:ring-ring"
    >
      <pre className="min-w-max">
        {parts.slice(0, MAX_LINES).map((part, index) =>
          part.kind === "gap" ? (
            <span
              // biome-ignore lint/suspicious/noArrayIndexKey: lines have no state.
              key={index}
              className="block bg-muted px-4 text-muted-foreground"
            >
              {`… ${part.count} unchanged lines\n`}
            </span>
          ) : (
            <span
              // biome-ignore lint/suspicious/noArrayIndexKey: lines have no state.
              key={index}
              className={`block px-4 ${COLORS[part.kind]}`}
            >
              {`${SIGNS[part.kind]} ${part.text}\n`}
            </span>
          ),
        )}
        {hidden > 0 && (
          <span className="block bg-muted px-4 font-medium">
            {`… ${hidden} more lines are not shown. Copy the definition to compare all of it.`}
          </span>
        )}
      </pre>
    </section>
  );
}

function Result({ text, base, publishing }: Props) {
  const { busy, outcome } = publishing;
  const box = useRef<HTMLDivElement>(null);
  // The button that was pressed can disappear with the answer.
  useEffect(() => {
    if (outcome) box.current?.focus();
  }, [outcome]);
  if (!outcome || busy) return null;
  const old =
    (outcome.kind === "checked" || outcome.kind === "refused") &&
    (outcome.text !== text || outcome.base !== base);
  return (
    <div ref={box} tabIndex={-1} className="space-y-3 outline-none">
      {old && (
        <p className="text-sm font-medium">
          The definition has changed since this answer. Check it again.
        </p>
      )}
      <Answer outcome={outcome} read={publishing.read} />
    </div>
  );
}

function Answer({ outcome, read }: { outcome: Outcome; read: () => void }) {
  switch (outcome.kind) {
    case "checked":
      return <Checked findings={outcome.findings} />;
    case "refused":
      return <Refused {...outcome} />;
    case "overtaken":
      return (
        <Box alert>
          <p className="font-medium">
            Not published: another version was published first.
          </p>
          <p>Your draft is intact. Look at the changes again.</p>
        </Box>
      );
    case "not-published":
      return (
        <Box alert>
          <p className="font-medium">
            The answer was lost, and your definition is not published.
          </p>
          <p>Your draft is intact. Check it again before you publish.</p>
        </Box>
      );
    case "superseded":
      return (
        <Box>
          <p className="font-medium">
            The text you sent before is published as version {outcome.version}{" "}
            of {outcome.name}.
          </p>
          <p>The changes you made after it are not published.</p>
        </Box>
      );
    case "unknown":
      return (
        <Box alert>
          <p className="font-medium">
            The answer was lost, so your definition may or may not be published.
          </p>
          <p>Your draft is intact. Read the published version to know.</p>
          <button type="button" className={buttonStyle} onClick={read}>
            Read the published version
          </button>
        </Box>
      );
  }
}

const EMPTY: Findings = {
  errors: [],
  failures: [],
  count: 0,
  examples: [],
  duplicates: [],
  hiddenDuplicates: false,
  removedSecrets: [],
  secretRecovery: [],
  secretData: { count: 0, examples: [] },
};

const hasDuplicates = (findings: Findings) =>
  findings.duplicates.length > 0 || findings.hiddenDuplicates;

function Checked({ findings }: { findings: Findings }) {
  if (
    !needsForce(findings) &&
    !hasDuplicates(findings) &&
    findings.secretData.count === 0
  )
    return (
      <p role="status" className="rounded-lg border bg-card p-4 text-sm">
        No problems found.
      </p>
    );
  return (
    <Box alert>
      <Problems findings={findings} />
    </Box>
  );
}

function Refused({
  action,
  error,
}: {
  action: "check" | "publish";
  error: unknown;
}) {
  const api = error instanceof ApiError ? error : null;
  const findings = (api && readFindings(api.details)) ?? EMPTY;
  const conflict =
    action === "publish" && api?.status === 409 && api.title === "Conflict";
  return (
    <Box alert>
      <p className="font-medium">
        {action === "check" ? "The check failed" : "Not published"}
        {": "}
        {conflict
          ? "the definition conflicts with what is published, for example with an entity of the same name"
          : (api?.title ?? "the server did not answer as expected")}
        .
      </p>
      <Problems findings={findings} />
      {error instanceof UnreachableError && (
        <p>
          If you signed in through a proxy, that session may have expired. To
          keep your draft, sign in again from another tab, then retry here.
        </p>
      )}
      {action === "publish" && <p>Your draft is intact.</p>}
      {api?.requestId && (
        <p className="text-xs text-muted-foreground">
          Request ID: {api.requestId}
        </p>
      )}
    </Box>
  );
}

const answer = (allowed: boolean) => (allowed ? "allowed" : "refused");
const listStyle = "list-disc space-y-1 pl-5";

function Problems({ findings }: { findings: Findings }) {
  const {
    errors,
    failures,
    duplicates,
    removedSecrets,
    secretRecovery,
    secretData,
  } = findings;
  return (
    <>
      {errors.length > 0 && <Violations items={errors} />}
      {failures.length > 0 && (
        <ul className={listStyle}>
          {failures.map((failure, index) => (
            // biome-ignore lint/suspicious/noArrayIndexKey: tests can have the same name.
            <li key={index}>
              {failure.test || "Test without a name"}: {failure.operation}{" "}
              should be {answer(failure.expected)}, but it is{" "}
              {answer(failure.got)}
            </li>
          ))}
        </ul>
      )}
      {hasDuplicates(findings) && (
        <div className="space-y-2">
          <p className="font-medium">
            Some records have the same value where it must be unique. Correct
            them first: this always prevents the publication, and some checks
            run only without it.
          </p>
          <ul className={listStyle}>
            {duplicates.map((group) => (
              <li key={group.fields.join() + group.ids.join()}>
                {group.fields.join(" + ")}:{" "}
                <span className="break-all font-mono text-xs">
                  {group.ids.join(", ")}
                </span>
              </li>
            ))}
            {findings.hiddenDuplicates && (
              <li>
                Records of other tenants have the same problem. They cannot be
                shown here.
              </li>
            )}
          </ul>
        </div>
      )}
      {secretData.count > 0 && (
        <Examples
          title={`${secretData.count === 1 ? "1 record holds" : `${secretData.count} records hold`} a secret field in readable data. Remove the field from the records and from the trash first: this always prevents the publication.`}
          {...secretData}
        />
      )}
      {removedSecrets.length > 0 && (
        <div className="space-y-2">
          <p className="font-medium">
            This definition removes secret fields that have stored values.
          </p>
          <ul className={listStyle}>
            {removedSecrets.map(({ field, count }) => (
              <li key={field}>
                <code className="text-xs">{field}</code>:{" "}
                {count === 1 ? "1 value" : `${count} values`}
              </li>
            ))}
          </ul>
        </div>
      )}
      {secretRecovery.length > 0 && (
        <div className="space-y-2">
          <p className="font-medium">
            Values that the new recovery key cannot open; add the new key as a
            reader first (<code>entitybase secrets recipients</code>).
          </p>
          <ul className={listStyle}>
            {secretRecovery.map(({ field, count }) => (
              <li key={field}>
                <code className="text-xs">{field}</code>:{" "}
                {count === 1 ? "1 value" : `${count} values`}
              </li>
            ))}
          </ul>
        </div>
      )}
      {findings.count > 0 && (
        <Examples
          title={
            findings.count === 1
              ? "1 problem in the existing records."
              : `${findings.count} problems in the existing records.`
          }
          count={findings.count}
          examples={findings.examples}
        />
      )}
    </>
  );
}

function Examples({
  title,
  count,
  examples,
}: Pick<Findings, "count" | "examples"> & { title: string }) {
  const hidden = count - examples.length;
  return (
    <div className="space-y-2">
      <p className="font-medium">{title}</p>
      <ul className={listStyle}>
        {examples.map((example, index) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: a record can appear twice.
          <li key={index}>
            <span className="break-all font-mono text-xs">{example.id}</span>
            <Violations items={example.errors} />
          </li>
        ))}
      </ul>
      {hidden > 0 && (
        <p>
          {examples.length < 20
            ? `${examples.length > 0 ? `The other ${hidden}` : "They"} are in records of other tenants, which cannot be shown here.`
            : `Only the first ${examples.length} are shown.`}
        </p>
      )}
    </div>
  );
}

function Violations({ items }: { items: Violation[] }) {
  return (
    <ul className={listStyle}>
      {items.map(({ path, message }, index) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: messages can repeat.
        <li key={index} className="break-words">
          {path && <code className="text-xs">{path}: </code>}
          {message}
        </li>
      ))}
    </ul>
  );
}

function Publish({
  name,
  version,
  findings,
  blocksData,
  publish,
}: {
  name: string;
  version: number;
  findings: Findings;
  /** A new entity has no records to read again. */
  blocksData: boolean;
  publish: () => void;
}) {
  const [typed, setTyped] = useState("");
  if (hasDuplicates(findings) || findings.secretData.count > 0) return null;
  const forced = needsForce(findings);
  const deleted = findings.removedSecrets.length > 0;
  return (
    <form
      className="space-y-3 rounded-lg border bg-card p-4"
      onSubmit={(event) => {
        event.preventDefault();
        if (!forced || typed === name) publish();
      }}
    >
      {forced && (
        <>
          {findings.count > 0 && (
            <p className="text-sm">
              If you publish anyway, those records stay as they are and are
              marked as invalid until somebody corrects them.
            </p>
          )}
          {deleted && (
            <p className="text-sm">
              If you publish anyway, the stored secrets listed above are deleted
              for good.
            </p>
          )}
          <div className="max-w-sm">
            <TextField
              label={`Type ${name} to publish anyway`}
              value={typed}
              onCommit={setTyped}
              mono
            />
          </div>
        </>
      )}
      {blocksData && (
        <p className="text-sm">
          Publishing stops reads and writes of all entities until it ends. With
          many records this can take several seconds.
        </p>
      )}
      <button
        type="submit"
        className={commandStyle}
        disabled={forced && typed !== name}
      >
        {forced ? "Publish anyway" : `Publish version ${version}`}
      </button>
    </form>
  );
}
