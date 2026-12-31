import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate } from "@tanstack/react-router";
import { useRef, useState } from "react";
import { apiGetEntity } from "./api";
import type { AppConfig } from "./config";
import { readDraft, writeDraft } from "./drafts";
import { buttonStyle, SelectField, TextField } from "./form-controls";
import { formatJson } from "./json-document";
import { usePublishPermission } from "./permissions";
import {
  type AccessResult,
  apiGetPermissions,
  apiTestAccess,
  type Operation,
  type Permissions,
  unknownRoles,
  updateDefinitionRules,
} from "./permissions-api";
import { ErrorState, LoadingState } from "./states";

const TITLES: Record<Operation, string> = {
  read: "Read",
  create: "Create",
  update: "Update",
  delete: "Delete",
  restore: "Restore",
  reveal: "Reveal",
};
const operations = [
  "read",
  "create",
  "update",
  "delete",
  "restore",
  "reveal",
] as const;
type Choice = { kind: "none" | "public" | "roles"; roles: string[] };

export function PermissionsSection({
  config,
  name,
  version,
  definition,
}: {
  config: AppConfig;
  name: string;
  version: number;
  definition: unknown;
}) {
  const permission = usePublishPermission(config);
  const query = useQuery({
    queryKey: ["permissions", name],
    queryFn: ({ signal }) =>
      apiGetPermissions(name, { signal, authDisabled: config.auth_disabled }),
    refetchOnWindowFocus: true,
  });
  if (query.isPending)
    return (
      <section aria-labelledby="permissions-heading" className="space-y-3">
        <h2 id="permissions-heading" className="text-sm font-semibold">
          Permissions
        </h2>
        <LoadingState label="Loading permissions…" />
      </section>
    );
  if (query.error)
    return (
      <section aria-labelledby="permissions-heading" className="space-y-3">
        <h2 id="permissions-heading" className="text-sm font-semibold">
          Permissions
        </h2>
        <ErrorState
          title="Could not load permissions"
          error={query.error}
          retry={() => void query.refetch()}
        />
      </section>
    );
  return (
    <PermissionPanel
      config={config}
      name={name}
      version={version}
      definition={definition}
      permissions={query.data}
      canEdit={permission.status === "allowed"}
      subject={permission.subject}
    />
  );
}

function PermissionPanel({
  config,
  name,
  version,
  definition,
  permissions,
  canEdit,
  subject,
}: {
  config: AppConfig;
  name: string;
  version: number;
  definition: unknown;
  permissions: Permissions;
  canEdit: boolean;
  subject: string;
}) {
  const navigate = useNavigate();
  const [roles, setRoles] = useState<string[]>([]);
  const [results, setResults] = useState<AccessResult[] | null>(null);
  const [testError, setTestError] = useState("");
  const [testing, setTesting] = useState(false);
  const testRequest = useRef(0);
  const [choices, setChoices] = useState<Record<string, Choice>>({});
  const [message, setMessage] = useState("");
  const unknown = (list: string[]) =>
    unknownRoles(list, permissions.known_roles);
  const changeRoles = (next: string[]) => {
    testRequest.current++;
    setRoles(next);
    setResults(null);
    setTestError("");
    setTesting(false);
  };
  const originalChoice = (op: Operation): Choice => {
    const item = permissions.operations.find((x) => x.operation === op);
    if (item?.inherited_from) return { kind: "none", roles: [] };
    return {
      kind:
        item?.kind === "public"
          ? "public"
          : item?.kind === "roles"
            ? "roles"
            : "none",
      roles: item?.roles ?? [],
    };
  };
  const setChoice = (op: Operation, choice: Choice) => {
    const next = { ...choices };
    const original = originalChoice(op);
    if (
      choice.kind === original.kind &&
      choice.roles.length === original.roles.length &&
      choice.roles.every((role, index) => role === original.roles[index])
    )
      delete next[op];
    else next[op] = choice;
    setChoices(next);
  };
  const updateChoice = (op: Operation, kind: Choice["kind"]) =>
    setChoice(op, {
      kind,
      roles:
        kind === "roles"
          ? (choices[op]?.roles ?? originalChoice(op).roles)
          : [],
    });
  const save = async () => {
    if (permissions.version !== version) {
      setMessage(
        "The entity version changed. Reload this page before editing permissions.",
      );
      return;
    }
    if (readDraft(subject, name)) {
      setMessage(
        "An unpublished draft already exists. Open the draft in the editor before changing permissions.",
      );
      return;
    }
    try {
      const latest = await apiGetEntity(name, {
        authDisabled: config.auth_disabled,
      });
      if (latest.version !== version) {
        setMessage(
          "The entity version changed. Reload this page before editing permissions.",
        );
        return;
      }
      const updates = Object.fromEntries(
        Object.entries(choices).map(([op, choice]) => [op, choice]),
      ) as Parameters<typeof updateDefinitionRules>[1];
      if (readDraft(subject, name)) {
        setMessage(
          "An unpublished draft already exists. Open the draft in the editor before changing permissions.",
        );
        return;
      }
      const text = formatJson(updateDefinitionRules(definition, updates));
      if (
        !writeDraft(subject, name, {
          text,
          base: version,
          savedAt: new Date().toISOString(),
        })
      ) {
        setMessage("Could not save the draft in this browser.");
        return;
      }
      void navigate({
        to: "/entities/$name/edit",
        params: { name },
        search: { view: "review" },
      });
    } catch (error) {
      setMessage(
        error instanceof Error ? error.message : "Could not make the draft.",
      );
    }
  };
  return (
    <section
      aria-labelledby="permissions-heading"
      className="space-y-4 rounded-lg border bg-card p-5"
    >
      <div>
        <h2 id="permissions-heading" className="text-sm font-semibold">
          Permissions
        </h2>
        <p className="mt-1 text-xs text-muted-foreground">
          Permissions for the current version, {version}.
        </p>
      </div>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[36rem] text-left text-sm">
          <thead>
            <tr className="border-b text-xs text-muted-foreground">
              <th className="py-2 pr-4 font-medium">Operation</th>
              <th className="py-2 font-medium">Who is allowed</th>
            </tr>
          </thead>
          <tbody className="divide-y">
            {operations
              .filter((op) =>
                permissions.operations.some((x) => x.operation === op),
              )
              .map((op) => {
                const item = permissions.operations.find(
                  (x) => x.operation === op,
                );
                return (
                  <tr key={op}>
                    <th scope="row" className="py-3 pr-4 font-medium">
                      {TITLES[op]}
                    </th>
                    <td className="py-3">
                      {!item || item.kind === "none" ? (
                        "Nobody"
                      ) : item.kind === "public" ? (
                        "Everybody without signing in"
                      ) : item.kind === "roles" ? (
                        <span className="flex flex-wrap gap-1">
                          {item.roles.map((role) => (
                            <span
                              key={role}
                              className="rounded-full border px-2 py-0.5 text-xs"
                            >
                              {role}
                            </span>
                          ))}
                        </span>
                      ) : (
                        <span>
                          <span className="font-medium">Special rule</span>
                          {item.rule && (
                            <code className="ml-2 break-all text-xs">
                              {item.rule}
                            </code>
                          )}{" "}
                          <Link
                            to="/entities/$name/edit"
                            params={{ name }}
                            className="text-primary underline-offset-4 hover:underline"
                          >
                            Open JSON editor
                          </Link>
                        </span>
                      )}
                      {item?.inherited_from && (
                        <p className="mt-1 text-xs text-muted-foreground">
                          Restore follows the delete rule.
                        </p>
                      )}
                      {item?.kind === "roles" &&
                        unknown(item.roles).length > 0 && (
                          <p className="mt-1 text-xs text-muted-foreground">
                            Unknown groups may be misspelled:{" "}
                            {unknown(item.roles).join(", ")}.
                          </p>
                        )}
                    </td>
                  </tr>
                );
              })}
          </tbody>
        </table>
      </div>
      <div className="space-y-3 border-t pt-4">
        <h3 className="text-sm font-semibold">Test access</h3>
        <GroupListEditor
          groups={roles}
          onChange={changeRoles}
          known={permissions.known_roles}
        />
        {unknown(roles).length > 0 && (
          <p className="text-xs text-muted-foreground">
            Unknown groups may be misspelled: {unknown(roles).join(", ")}.
          </p>
        )}
        <button
          type="button"
          className={buttonStyle}
          disabled={testing}
          onClick={() => {
            const request = ++testRequest.current;
            setTestError("");
            setResults(null);
            setTesting(true);
            void apiTestAccess(name, roles, {
              authDisabled: config.auth_disabled,
            })
              .then((answer) => {
                if (request === testRequest.current) setResults(answer);
              })
              .catch((error: unknown) => {
                if (request === testRequest.current)
                  setTestError(
                    error instanceof Error
                      ? error.message
                      : "Could not test access.",
                  );
              })
              .finally(() => {
                if (request === testRequest.current) setTesting(false);
              });
          }}
        >
          Test access
        </button>
        {testError && (
          <p role="alert" className="text-sm text-destructive">
            {testError}
          </p>
        )}
        {results && (
          <ul className="space-y-1 text-sm">
            {results
              .filter((result) =>
                permissions.operations.some(
                  (x) => x.operation === result.operation,
                ),
              )
              .map((result) => (
                <li key={result.operation}>
                  <strong>{TITLES[result.operation]}:</strong>{" "}
                  {result.result === "yes"
                    ? "Allowed"
                    : result.result === "no"
                      ? "Refused"
                      : `Depends on ${result.depends_on.map((x) => (x === "record" ? "the record" : x === "subject" ? "the user" : x)).join(", ")}`}
                </li>
              ))}
          </ul>
        )}
      </div>
      {canEdit && (
        <div className="space-y-3 border-t pt-4">
          <h3 className="text-sm font-semibold">Edit permissions</h3>
          <p className="text-xs text-muted-foreground">
            Changes become a definition draft and open in Review.
          </p>
          {operations
            .filter((op) =>
              permissions.operations.some((x) => x.operation === op),
            )
            .map((op) => {
              const item = permissions.operations.find(
                (x) => x.operation === op,
              );
              if (item?.kind === "complex") return null;
              const selected = choices[op] ?? originalChoice(op);
              const bad = unknown(selected.roles);
              return (
                <div key={op} className="space-y-2 rounded-md border p-3">
                  <SelectField
                    label={TITLES[op]}
                    value={selected.kind}
                    options={
                      op === "reveal"
                        ? ["none", "roles"]
                        : ["none", "public", "roles"]
                    }
                    labels={{
                      none: op === "restore" ? "Same as delete" : "Nobody",
                      public: "Everybody",
                      roles: "Groups",
                    }}
                    onChange={(kind) =>
                      updateChoice(op, kind as Choice["kind"])
                    }
                  />
                  {selected.kind === "roles" && (
                    <>
                      <GroupListEditor
                        groups={selected.roles}
                        onChange={(next) =>
                          setChoice(op, { kind: "roles", roles: next })
                        }
                        known={permissions.known_roles}
                      />
                      {bad.length > 0 && (
                        <p className="text-xs text-muted-foreground">
                          Unknown groups may be misspelled: {bad.join(", ")}.
                        </p>
                      )}
                    </>
                  )}
                </div>
              );
            })}
          <button
            type="button"
            className={buttonStyle}
            disabled={
              Object.keys(choices).length === 0 ||
              Object.values(choices).some(
                (choice) =>
                  choice.kind === "roles" && choice.roles.length === 0,
              )
            }
            title={
              Object.values(choices).some(
                (choice) =>
                  choice.kind === "roles" && choice.roles.length === 0,
              )
                ? "Add at least one group."
                : undefined
            }
            onClick={() => void save()}
          >
            Save draft and review
          </button>
          {Object.values(choices).some(
            (choice) => choice.kind === "roles" && choice.roles.length === 0,
          ) && (
            <p className="text-xs text-muted-foreground">
              Add at least one group to save.
            </p>
          )}
          {message && (
            <p role="status" className="text-sm">
              {message}
              {readDraft(subject, name) && (
                <Link
                  to="/entities/$name/edit"
                  params={{ name }}
                  className="ml-1 text-primary underline"
                >
                  Open the existing draft
                </Link>
              )}
            </p>
          )}
        </div>
      )}
    </section>
  );
}

function GroupListEditor({
  groups,
  onChange,
  known,
}: {
  groups: string[];
  onChange: (groups: string[]) => void;
  known: string[];
}) {
  const [input, setInput] = useState("");
  const add = () => {
    const group = input.trim();
    if (group && !groups.includes(group)) onChange([...groups, group]);
    setInput("");
  };
  return (
    <div className="space-y-2">
      <form
        className="flex flex-wrap items-end gap-2"
        onSubmit={(event) => {
          event.preventDefault();
          add();
        }}
      >
        <div className="min-w-52 flex-1">
          <TextField
            label="Add a group"
            value={input}
            onCommit={setInput}
            suggestions={known}
          />
        </div>
        <button type="submit" className={buttonStyle}>
          Add group
        </button>
      </form>
      {groups.length > 0 && (
        <ul className="flex flex-wrap gap-2">
          {groups.map((group) => (
            <li key={group}>
              <button
                type="button"
                className="rounded-full border px-2 py-1 text-xs"
                aria-label={`Remove group ${group}`}
                onClick={() =>
                  onChange(groups.filter((item) => item !== group))
                }
              >
                {group} ×
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
