import { X } from "lucide-react";
import { type MouseEvent, type ReactNode, useId, useState } from "react";
import {
  AUTH_DEFAULTS,
  allowedTexts,
  defaultProblem,
  type Fields,
  fieldSchema,
  firstDefault,
  hasSimpleDefault,
  indexProblem,
  isIndexable,
  isRelation,
  isScalar,
  isText,
  MAX_GROUP,
  MAX_SEARCH,
  MAX_UNIQUE,
  namesOf,
  readRelation,
  relationKind,
  relationProblem,
  searchProblem,
  uniqueProblem,
} from "./definition-parts";
import { JsonOnly, useEditing } from "./editing";
import { limitError } from "./field-model";
import { isStrings, readIndex, writeIndex } from "./field-references";
import {
  buttonStyle,
  CheckField,
  controlStyle,
  SelectField,
  TextField,
} from "./form-controls";
import { parseJson } from "./json";
import { isJsonObject, setIn } from "./json-document";
import { Select } from "./select";

export function PartsEditor({ fields }: { fields: Fields }) {
  return (
    <>
      <Relations fields={fields} />
      <Defaults fields={fields} />
      <Indexes fields={fields} />
      <Unique fields={fields} />
      <Search fields={fields} />
    </>
  );
}

function Section({
  title,
  hint,
  children,
}: {
  title: string;
  hint: string;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section
      aria-labelledby={id}
      // Takes the focus when the button that had it is removed.
      tabIndex={-1}
      className="space-y-3 outline-none"
    >
      <div className="space-y-1">
        <h2 id={id} className="text-sm font-semibold">
          {title}
        </h2>
        <p className="text-xs text-muted-foreground">{hint}</p>
      </div>
      {children}
    </section>
  );
}

const keepFocus = (event: MouseEvent<HTMLElement>) =>
  event.currentTarget.closest("section")?.focus();

function Rows({ children }: { children: ReactNode[] }) {
  return children.length > 0 ? (
    <ul className="divide-y rounded-lg border bg-card">{children}</ul>
  ) : null;
}

function Problem({ children }: { children: string | null }) {
  return children ? (
    <p className="text-xs text-destructive">{children}.</p>
  ) : null;
}

function Remove({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button
      type="button"
      aria-label={label}
      className={`${buttonStyle} text-destructive`}
      onClick={(event) => {
        keepFocus(event);
        onClick();
      }}
    >
      Remove
    </button>
  );
}

/** A choice and a button, so that moving through the list adds nothing. */
function AddField({
  label,
  action = "Add",
  options,
  onAdd,
}: {
  label: string;
  action?: string;
  options: string[];
  onAdd: (name: string) => void;
}) {
  const [chosen, setChosen] = useState("");
  const value = options.includes(chosen) ? chosen : "";
  if (options.length === 0) return null;
  return (
    <div className="flex min-w-0 items-center gap-2">
      <Select
        aria-label={label}
        value={value}
        onChange={(event) => setChosen(event.target.value)}
        wrapperClassName="flex-1 sm:w-60 sm:flex-none"
        className={controlStyle}
      >
        <option value="">Choose a field…</option>
        {options.map((option) => (
          <option key={option}>{option}</option>
        ))}
      </Select>
      <button
        type="button"
        aria-label={`${action}: ${label}`}
        disabled={value === ""}
        className={`${buttonStyle} shrink-0`}
        onClick={() => {
          setChosen("");
          onAdd(value);
        }}
      >
        {action}
      </button>
    </div>
  );
}

/** Names in the order in which the server uses them. */
function Names({
  names,
  of,
  onRemove,
}: {
  names: string[];
  of: string;
  onRemove: (index: number) => void;
}) {
  return (
    <ol aria-label={`Fields of ${of}`} className="flex flex-wrap gap-2">
      {names.map((name, index) => (
        <li
          // biome-ignore lint/suspicious/noArrayIndexKey: names can repeat.
          key={index}
          className="flex items-center gap-1 rounded-full border bg-background pl-3 font-mono text-sm"
        >
          <span className="break-all">{name}</span>
          <button
            type="button"
            aria-label={`Remove ${name} from ${of}`}
            onClick={(event) => {
              keepFocus(event);
              onRemove(index);
            }}
            className="grid size-8 place-items-center rounded-full text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
          >
            <X aria-hidden="true" className="size-3.5" />
          </button>
        </li>
      ))}
    </ol>
  );
}

/** Reads a list of the definition and removes it when it becomes empty. */
function useList(key: string) {
  const { definition, edit } = useEditing();
  const value = definition[key] ?? [];
  const entries = Array.isArray(value) ? (value as unknown[]) : null;
  const save = (next: unknown[]) =>
    edit([key], next.length > 0 ? next : undefined);
  return {
    entries,
    add: (entry: unknown) => save([...(entries ?? []), entry]),
    set: (index: number, entry: unknown) =>
      save(setIn(entries, [index], entry) as unknown[]),
    save,
  };
}

function useMembers(key: string) {
  const { definition, edit } = useEditing();
  const value = definition[key] ?? {};
  return {
    entries: isJsonObject(value) ? Object.entries(value) : null,
    set: (name: string, next: unknown, typing = false) => {
      const members = setIn(value, [name], next);
      edit([key], members, typing);
    },
    remove: (name: string) => {
      const members = setIn(value, [name], undefined) as object;
      edit([key], Object.keys(members).length > 0 ? members : undefined);
    },
  };
}

const without = (names: string[], index: number) =>
  names.filter((_, position) => position !== index);

const UNKNOWN = "This part cannot be shown here.";

function Indexes({ fields }: { fields: Fields }) {
  const { entries, add, set } = useList("indexes");
  const indexes = entries?.map(readIndex) ?? [];
  const single = indexes.flatMap((index) =>
    index && !index.fold && index.fields.length === 1 ? index.fields : [],
  );
  return (
    <Section
      title="Indexes"
      hint="Needed to filter and sort by a field. With more than one field the order matters: filters start from the first."
    >
      {entries ? (
        <>
          <Rows>
            {indexes.map((index, position) => {
              const name = `index ${position + 1}`;
              return (
                // biome-ignore lint/suspicious/noArrayIndexKey: entries have no other identity.
                <li key={position} className="space-y-3 p-3">
                  {index ? (
                    <>
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <Names
                          names={index.fields}
                          of={name}
                          onRemove={(item) => {
                            const names = without(index.fields, item);
                            set(
                              position,
                              names.length > 0
                                ? writeIndex({ ...index, fields: names })
                                : undefined,
                            );
                          }}
                        />
                        <Remove
                          label={`Remove ${name}`}
                          onClick={() => set(position, undefined)}
                        />
                      </div>
                      <div className="flex flex-wrap items-center gap-x-6 gap-y-2">
                        {!index.fold &&
                          index.fields.length < MAX_GROUP &&
                          index.fields.every(
                            (field) => fields.get(field)?.scalar,
                          ) && (
                            <AddField
                              label={`Another field for ${name}`}
                              options={namesOf(fields, isScalar, index.fields)}
                              onAdd={(field) =>
                                set(
                                  position,
                                  writeIndex({
                                    ...index,
                                    fields: [...index.fields, field],
                                  }),
                                )
                              }
                            />
                          )}
                        {(index.fold ||
                          (index.fields.length === 1 &&
                            fields.get(index.fields[0] ?? "")?.kind ===
                              "string")) && (
                          <CheckField
                            label="Ignore upper and lower case"
                            checked={index.fold}
                            onChange={(fold) =>
                              set(position, writeIndex({ ...index, fold }))
                            }
                          />
                        )}
                      </div>
                      <Problem>
                        {indexProblem(entries, position, fields)}
                      </Problem>
                    </>
                  ) : (
                    <JsonOnly path={["indexes", position]}>{UNKNOWN}</JsonOnly>
                  )}
                </li>
              );
            })}
          </Rows>
          <AddField
            label="Field for a new index"
            action="Add index"
            options={namesOf(fields, isIndexable, single)}
            onAdd={add}
          />
        </>
      ) : (
        <JsonOnly path={["indexes"]}>{UNKNOWN}</JsonOnly>
      )}
    </Section>
  );
}

function Unique({ fields }: { fields: Fields }) {
  const { entries, add, set } = useList("unique");
  return (
    <Section
      title="Unique values"
      hint="Two records cannot have the same value, or the same combination of values."
    >
      {entries ? (
        <>
          <Rows>
            {entries.map((names, position) => {
              const name = `constraint ${position + 1}`;
              return (
                // biome-ignore lint/suspicious/noArrayIndexKey: entries have no other identity.
                <li key={position} className="space-y-3 p-3">
                  {isStrings(names) ? (
                    <>
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <Names
                          names={names}
                          of={name}
                          onRemove={(item) => {
                            const next = without(names, item);
                            set(position, next.length > 0 ? next : undefined);
                          }}
                        />
                        <Remove
                          label={`Remove ${name}`}
                          onClick={() => set(position, undefined)}
                        />
                      </div>
                      {names.length < MAX_GROUP && (
                        <AddField
                          label={`Another field for ${name}`}
                          options={namesOf(fields, isScalar, names)}
                          onAdd={(field) => set(position, [...names, field])}
                        />
                      )}
                      <Problem>
                        {uniqueProblem(entries, position, fields)}
                      </Problem>
                    </>
                  ) : (
                    <JsonOnly path={["unique", position]}>{UNKNOWN}</JsonOnly>
                  )}
                </li>
              );
            })}
          </Rows>
          {entries.length < MAX_UNIQUE ? (
            <AddField
              label="Field for a new constraint"
              action="Add constraint"
              options={namesOf(fields, isScalar)}
              onAdd={(field) => add([field])}
            />
          ) : (
            <p className="text-xs text-muted-foreground">
              An entity can have at most {MAX_UNIQUE} constraints.
            </p>
          )}
        </>
      ) : (
        <JsonOnly path={["unique"]}>{UNKNOWN}</JsonOnly>
      )}
    </Section>
  );
}

function Search({ fields }: { fields: Fields }) {
  const { entries, save } = useList("search");
  return (
    <Section
      title="Text search"
      hint={`Up to ${MAX_SEARCH} text fields where the search looks for words.`}
    >
      {isStrings(entries) ? (
        <>
          {entries.length > 0 && (
            <Names
              names={entries}
              of="text search"
              onRemove={(index) => save(without(entries, index))}
            />
          )}
          <Problem>{searchProblem(entries, fields)}</Problem>
          {entries.length < MAX_SEARCH && (
            <AddField
              label="Field for the text search"
              options={namesOf(fields, isText, entries)}
              onAdd={(field) => save([...entries, field])}
            />
          )}
        </>
      ) : (
        <JsonOnly path={["search"]}>{UNKNOWN}</JsonOnly>
      )}
    </Section>
  );
}

const SOURCES = [...AUTH_DEFAULTS, "value"];
const SOURCE_LABELS: Record<string, string> = {
  "$auth.sub": "The signed-in user",
  "$auth.tenant": "The user's tenant",
  value: "A fixed value",
};

function Defaults({ fields }: { fields: Fields }) {
  const { definition } = useEditing();
  const { entries, set, remove } = useMembers("defaults");
  const used = entries?.map(([name]) => name) ?? [];
  return (
    <Section
      title="Default values"
      hint="A fixed value is used when the field is missing. The user and the tenant are always set by the server, and clients cannot send them."
    >
      {entries ? (
        <>
          <Rows>
            {entries.map(([name, value]) => (
              <li key={name} className="space-y-3 p-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="break-all font-mono text-sm font-medium">
                    {name}
                  </span>
                  <Remove
                    label={`Remove the default of ${name}`}
                    onClick={() => remove(name)}
                  />
                </div>
                <DefaultValue
                  name={name}
                  value={value}
                  fields={fields}
                  onChange={(next, typing) => set(name, next, typing)}
                />
                <Problem>
                  {defaultProblem(name, value, definition, fields)}
                </Problem>
              </li>
            ))}
          </Rows>
          <AddField
            label="Field for a new default value"
            action="Add default"
            options={namesOf(fields, hasSimpleDefault, used)}
            onAdd={(name) => {
              const info = fields.get(name);
              if (info)
                set(name, firstDefault(info, fieldSchema(definition, name)));
            }}
          />
        </>
      ) : (
        <JsonOnly path={["defaults"]}>{UNKNOWN}</JsonOnly>
      )}
    </Section>
  );
}

function DefaultValue({
  name,
  value,
  fields,
  onChange,
}: {
  name: string;
  value: unknown;
  fields: Fields;
  onChange: (next: unknown, typing?: boolean) => void;
}) {
  const { definition } = useEditing();
  const info = fields.get(name);
  const label = `Value of ${name}`;
  const spelling = JSON.stringify(value);
  if (info?.kind === "string" && typeof value === "string") {
    const schema = fieldSchema(definition, name);
    const allowed = allowedTexts(schema);
    const auth = AUTH_DEFAULTS.includes(value);
    return (
      <div className="grid gap-4 sm:grid-cols-2">
        <SelectField
          label={`Source of ${name}`}
          value={auth ? value : "value"}
          options={SOURCES}
          labels={SOURCE_LABELS}
          onChange={(source) =>
            onChange(source === "value" ? firstDefault(info, schema) : source)
          }
        />
        {auth ? null : allowed ? (
          <SelectField
            label={label}
            value={value}
            options={[...new Set([...allowed, value])]}
            onChange={onChange}
          />
        ) : (
          <TextField
            label={label}
            value={value}
            error={(text) =>
              text.startsWith("$auth.") ? "Choose the source instead" : null
            }
            onCommit={(text) => onChange(text, true)}
          />
        )}
      </div>
    );
  }
  if (info?.kind === "boolean" && typeof value === "boolean")
    return (
      <SelectField
        label={label}
        value={spelling}
        options={["true", "false"]}
        onChange={(next) => onChange(next === "true")}
      />
    );
  if (
    (info?.kind === "number" || info?.kind === "integer") &&
    /^-?\d/.test(spelling)
  ) {
    const limit = { key: "", label: "", value: info.kind } as const;
    return (
      <TextField
        label={label}
        value={spelling}
        error={(text) =>
          text === "" ? "Enter a number" : limitError(limit, text)
        }
        onCommit={(text) => onChange(parseJson(text), true)}
        numeric
        mono
      />
    );
  }
  return (
    <JsonOnly path={["defaults", name]}>
      This value can only be changed as JSON.
    </JsonOnly>
  );
}

function Relations({ fields }: { fields: Fields }) {
  const { entities } = useEditing();
  const { entries, set, remove } = useMembers("relations");
  const names = entities?.map((entity) => entity.name) ?? null;
  const used = entries?.map(([name]) => name) ?? [];
  return (
    <Section
      title="Relations"
      hint="A text field can point to one record of another entity, and a list of texts to many."
    >
      {entries ? (
        <>
          <Rows>
            {entries.map(([name, value]) => {
              const relation = readRelation(value);
              const kinds = [relationKind(fields.get(name)), relation?.kind];
              return (
                <li key={name} className="space-y-3 p-3">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="break-all font-mono text-sm font-medium">
                      {name}
                    </span>
                    <Remove
                      label={`Remove the relation of ${name}`}
                      onClick={() => remove(name)}
                    />
                  </div>
                  {relation ? (
                    <>
                      <div className="grid items-end gap-4 sm:grid-cols-3">
                        <SelectField
                          label={`Entity of ${name}`}
                          value={relation.entity}
                          options={[
                            ...new Set([relation.entity, ...(names ?? [])]),
                          ].sort()}
                          labels={{ "": "Choose an entity…" }}
                          onChange={(entity) =>
                            set(name, setIn(value, ["entity"], entity))
                          }
                        />
                        <SelectField
                          label={`${name} points to`}
                          value={relation.kind}
                          options={["one", "many"].filter((kind) =>
                            kinds.includes(kind),
                          )}
                          labels={{ one: "One record", many: "Many records" }}
                          onChange={(kind) => {
                            const next = setIn(value, ["kind"], kind);
                            set(
                              name,
                              kind === "many"
                                ? setIn(next, ["onDelete"], undefined)
                                : next,
                            );
                          }}
                        />
                        {(relation.kind === "one" ||
                          relation.onDelete === "cascade") && (
                          <SelectField
                            label={`When the record of ${name} is deleted`}
                            value={relation.onDelete}
                            options={["restrict", "cascade"]}
                            labels={{
                              restrict: "Refuse the deletion",
                              cascade: "Delete these records too",
                            }}
                            onChange={(onDelete) =>
                              set(name, setIn(value, ["onDelete"], onDelete))
                            }
                          />
                        )}
                      </div>
                      <Problem>
                        {relationProblem(name, relation, fields, names)}
                      </Problem>
                    </>
                  ) : (
                    <JsonOnly path={["relations", name]}>{UNKNOWN}</JsonOnly>
                  )}
                </li>
              );
            })}
          </Rows>
          <AddField
            label="Field for a new relation"
            action="Add relation"
            options={namesOf(fields, isRelation, used)}
            onAdd={(name) =>
              set(name, { entity: "", kind: relationKind(fields.get(name)) })
            }
          />
        </>
      ) : (
        <JsonOnly path={["relations"]}>{UNKNOWN}</JsonOnly>
      )}
    </Section>
  );
}
