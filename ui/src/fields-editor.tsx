import { ArrowDown, ArrowUp, ChevronRight } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { EditingContext, JsonOnly, useEditing } from "./editing";
import {
  addField,
  canBeReadOnly,
  changeType,
  choicesError,
  choicesText,
  duplicateField,
  entityNameError,
  FIELD_TYPES,
  type Field,
  type FieldType,
  fieldNameError,
  fieldShape,
  hasChoices,
  hiddenSettings,
  limitError,
  limitsOf,
  limitText,
  MAX_LEVEL,
  moveField,
  readFields,
  removeField,
  renameField,
  setChoices,
  setLimit,
  setNullable,
  setRequired,
} from "./field-model";
import {
  brokenReferences,
  collectFields,
  fieldPathOf,
  type OtherEntity,
  type Reference,
  removeReferences,
  renameReferences,
  usesOf,
} from "./field-references";
import {
  buttonStyle,
  CheckField,
  Note,
  SelectField,
  TextField,
} from "./form-controls";
import {
  isJsonObject,
  type JsonObject,
  type JsonPath,
  setIn,
} from "./json-document";
import { PartsEditor } from "./parts-editor";

const FORMATS = [
  "date-time",
  "date",
  "time",
  "duration",
  "email",
  "hostname",
  "ipv4",
  "ipv6",
  "uri",
  "uuid",
];

const VISUAL = [
  "name",
  "schema",
  "relations",
  "defaults",
  "indexes",
  "unique",
  "search",
];

export function FieldsEditor({
  definition,
  entities,
  isNew,
  onChange,
  openJson,
}: {
  definition: JsonObject;
  entities: OtherEntity[] | null;
  isNew: boolean;
  onChange: (next: unknown, typing: boolean) => void;
  openJson: (path: JsonPath) => void;
}) {
  const schema = definition.schema;
  const secrets = secretNames(definition);
  const others = Object.keys(definition).filter(
    (key) =>
      !VISUAL.includes(key) && !(key === "secrets" && secrets.length > 0),
  );
  const fields = useMemo(() => collectFields(schema), [schema]);
  const broken = useMemo(
    () => brokenReferences(definition, entities ?? []),
    [definition, entities],
  );
  return (
    <EditingContext
      value={{
        definition,
        isNew,
        entities,
        replace: (next) => onChange(next, false),
        edit: (path, next, typing = false) =>
          onChange(setIn(definition, path, next), typing),
        openJson,
      }}
    >
      <div className="space-y-5">
        {isNew && (
          <div className="max-w-sm">
            <TextField
              label="Entity name"
              value={typeof definition.name === "string" ? definition.name : ""}
              error={entityNameError}
              hint="It cannot change after the first publication."
              onCommit={(name) =>
                onChange(setIn(definition, ["name"], name), true)
              }
              mono
            />
          </div>
        )}
        <BrokenReferences references={broken} />
        <section aria-labelledby="fields-heading" className="space-y-3">
          <h2 id="fields-heading" className="text-sm font-semibold">
            Fields
          </h2>
          {isJsonObject(schema) && schema.type === "object" ? (
            <>
              <FieldList schema={schema} path={["schema"]} level={1} />
              <HiddenSettings schema={schema} path={["schema"]} />
            </>
          ) : (
            <JsonOnly path={["schema"]}>
              The schema is missing or is not an object.
            </JsonOnly>
          )}
        </section>
        {isJsonObject(schema) && schema.type === "object" && (
          <PartsEditor fields={fields} />
        )}
        {secrets.length > 0 && (
          <JsonOnly path={["secrets"]}>
            {`Secret fields, kept as they are: ${secrets.join(", ")}.`}
          </JsonOnly>
        )}
        {others.length > 0 && (
          <p className="text-sm text-muted-foreground">
            Only in the JSON view: {others.join(", ")}.
          </p>
        )}
      </div>
    </EditingContext>
  );
}

function BrokenReferences({ references }: { references: Reference[] }) {
  const places = new Map<string, { path: JsonPath; names: string[] }>();
  for (const { where, entity, field, path } of references) {
    const place = places.get(where) ?? { path, names: [] };
    place.names.push(entity === null ? field : `${entity}.${field}`);
    places.set(where, place);
  }
  return (
    <div role="status">
      {references.length > 0 && (
        <div className="space-y-3 rounded-lg border border-destructive/40 bg-card p-4">
          <p className="text-sm font-medium">
            These parts use fields that do not exist. Correct them before you
            publish.
          </p>
          <ul className="space-y-2">
            {[...places].map(([where, { path, names }]) => {
              const text = `${where}: ${names.join(", ")}`;
              return (
                <li key={where}>
                  {path.length > 0 ? (
                    <JsonOnly path={path}>{text}</JsonOnly>
                  ) : (
                    <Note>{text} (change it in that entity)</Note>
                  )}
                </li>
              );
            })}
          </ul>
        </div>
      )}
    </div>
  );
}

/** Names of the secret fields. The form only shows them; the JSON view edits them. */
function secretNames(definition: JsonObject): string[] {
  const { secrets } = definition;
  return isJsonObject(secrets) ? Object.keys(secrets) : [];
}

/** Tells what else changes with the field, when something uses it. */
function deletionQuestion(name: string, uses: Reference[]): string | null {
  if (uses.length === 0) return null;
  const places = (linked: boolean) =>
    [
      ...new Set(
        uses.filter((use) => use.linked === linked).map((use) => use.where),
      ),
    ]
      .map((where) => `\n- ${where}`)
      .join("");
  const removed = places(true);
  const manual = places(false);
  return [
    `Delete ${name}? It is still in use.`,
    removed && `These parts will be removed with it:${removed}`,
    manual && `You will have to correct these parts yourself:${manual}`,
  ]
    .filter(Boolean)
    .join("\n\n");
}

function HiddenSettings({
  schema,
  path,
}: {
  schema: JsonObject;
  path: JsonPath;
}) {
  const hidden = hiddenSettings(schema);
  if (hidden.length === 0) return null;
  return (
    <JsonOnly path={path}>
      {`Other settings, kept as they are: ${hidden.join(", ")}.`}
    </JsonOnly>
  );
}

function FieldList({
  schema,
  path,
  level,
}: {
  schema: JsonObject;
  path: JsonPath;
  level: number;
}) {
  const { definition, entities, edit, replace } = useEditing();
  const [open, setOpen] = useState<string | null>(null);
  const [focus, setFocus] = useState<string | null>(null);
  const list = useRef<HTMLDivElement>(null);
  // Rows are found by position, because their names can be any text.
  useEffect(() => {
    if (!focus) return;
    const target = list.current?.querySelector<HTMLElement>(
      `:scope > ${focus}`,
    );
    target?.focus();
    if (target instanceof HTMLInputElement) target.select();
    setFocus(null);
  }, [focus]);
  const fields = readFields(schema);
  if (!fields)
    return (
      <JsonOnly path={path}>This list of fields cannot be shown here.</JsonOnly>
    );
  const names = fields.map((field) => field.name);
  const row = (name: string, order: string[]) =>
    `ol > li:nth-child(${order.indexOf(name) + 1})`;
  const orderOf = (next: JsonObject) =>
    Object.keys((next.properties ?? {}) as JsonObject);
  const show = (result: { schema: JsonObject; name: string }) => {
    edit(path, result.schema);
    setOpen(result.name);
    setFocus(`${row(result.name, orderOf(result.schema))} input[type=text]`);
  };
  return (
    <div ref={list} className="space-y-3">
      {fields.length === 0 ? (
        <p className="rounded-lg border bg-card p-4 text-sm text-muted-foreground">
          No fields yet.
        </p>
      ) : (
        <ol className="divide-y rounded-lg border bg-card">
          {fields.map((field, index) => (
            <FieldRow
              // The row stays while its field is renamed, and keeps the focus.
              // biome-ignore lint/suspicious/noArrayIndexKey: see above.
              key={index}
              field={field}
              schema={schema}
              path={path}
              level={level}
              open={open === field.name}
              toggle={() => setOpen(open === field.name ? null : field.name)}
              rename={(name) => {
                const next = setIn(
                  definition,
                  path,
                  renameField(schema, field.name, name),
                ) as JsonObject;
                const from = fieldPathOf([...path, "properties", field.name]);
                const to = from?.replace(/[^.]+$/, name);
                replace(from && to ? renameReferences(next, from, to) : next);
                setOpen(name);
              }}
              move={(step) => {
                const next = moveField(schema, field.name, step);
                edit(path, next);
                const order = orderOf(next);
                const position = order.indexOf(field.name);
                // At the end of the list only the other button still works.
                const up =
                  step < 0 ? position > 0 : position === order.length - 1;
                setFocus(
                  `${row(field.name, order)} button[data-move=${up ? "up" : "down"}]`,
                );
              }}
              duplicate={() => show(duplicateField(schema, field.name))}
              remove={() => {
                const used = fieldPathOf([...path, "properties", field.name]);
                const question =
                  used &&
                  deletionQuestion(
                    used,
                    usesOf(definition, entities ?? [], used),
                  );
                if (question && !window.confirm(question)) return;
                const next = setIn(
                  definition,
                  path,
                  removeField(schema, field.name),
                ) as JsonObject;
                replace(used ? removeReferences(next, used) : next);
                setOpen(null);
                setFocus("button");
              }}
              first={index === 0}
              last={index === fields.length - 1}
              names={names}
            />
          ))}
        </ol>
      )}
      <button
        type="button"
        className={buttonStyle}
        onClick={() => show(addField(schema))}
      >
        Add field
      </button>
    </div>
  );
}

function typeLabel(schema: unknown): string {
  const shape = fieldShape(schema);
  if (shape.kind === "advanced") return "advanced";
  const label =
    shape.type === "array"
      ? `list of ${typeLabel((schema as JsonObject).items ?? {})}`
      : shape.type;
  return shape.nullable ? `${label} or null` : label;
}

interface FieldRowProps {
  field: Field;
  schema: JsonObject;
  path: JsonPath;
  level: number;
  open: boolean;
  first: boolean;
  last: boolean;
  /** Every name of the list, the one of this field included. */
  names: string[];
  toggle: () => void;
  rename: (name: string) => void;
  move: (step: -1 | 1) => void;
  duplicate: () => void;
  remove: () => void;
}

function FieldRow(props: FieldRowProps) {
  const { field, schema, path, level, open } = props;
  const { edit, isNew } = useEditing();
  const fieldPath = [...path, "properties", field.name];
  const definition = isJsonObject(field.schema) ? field.schema : null;
  const readOnly = definition?.readOnly === true;
  const moveStyle =
    "grid size-9 place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-30";
  return (
    <li>
      <div className="flex items-center gap-1 pr-2">
        <button
          type="button"
          aria-expanded={open}
          onClick={props.toggle}
          className="flex min-h-12 min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2 text-left text-sm focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRight
            aria-hidden="true"
            className={`size-4 shrink-0 text-muted-foreground ${open ? "rotate-90" : ""}`}
          />
          <span className="min-w-0 break-all font-mono font-medium">
            {field.name}
          </span>{" "}
          <span className="text-muted-foreground">
            {typeLabel(field.schema)}
          </span>{" "}
          {field.required && <Tag>required</Tag>}{" "}
          {readOnly && <Tag>read-only</Tag>}
        </button>
        <button
          type="button"
          data-move="up"
          disabled={props.first}
          aria-label={`Move ${field.name} up`}
          onClick={() => props.move(-1)}
          className={moveStyle}
        >
          <ArrowUp aria-hidden="true" className="size-4" />
        </button>
        <button
          type="button"
          data-move="down"
          disabled={props.last}
          aria-label={`Move ${field.name} down`}
          onClick={() => props.move(1)}
          className={moveStyle}
        >
          <ArrowDown aria-hidden="true" className="size-4" />
        </button>
      </div>
      {open && (
        <fieldset
          aria-label={`Settings of ${field.name}`}
          className="space-y-4 border-t bg-muted/30 p-4"
        >
          <div className="grid gap-4 sm:grid-cols-2">
            <TextField
              label="Name"
              value={field.name}
              error={(name) =>
                fieldNameError(
                  name,
                  props.names.filter((item) => item !== field.name),
                  level,
                )
              }
              onCommit={props.rename}
              hint={
                isNew
                  ? undefined
                  : "Renaming does not change the existing records."
              }
              lazy
              mono
            />
            {definition && <TypeSelect schema={definition} path={fieldPath} />}
          </div>
          <div className="flex flex-wrap gap-x-6">
            <CheckField
              label="Required"
              checked={field.required}
              onChange={(checked) =>
                edit(path, setRequired(schema, field.name, checked))
              }
            />
            {definition && (readOnly || canBeReadOnly(fieldPath)) && (
              <CheckField
                label="Read-only"
                checked={readOnly}
                onChange={(checked) =>
                  edit([...fieldPath, "readOnly"], checked || undefined)
                }
              />
            )}
            {definition && (
              <NullableCheck schema={definition} path={fieldPath} />
            )}
          </div>
          <Settings schema={field.schema} path={fieldPath} level={level} />
          <div className="flex flex-wrap gap-2 border-t pt-4">
            <button
              type="button"
              className={buttonStyle}
              onClick={props.duplicate}
            >
              Duplicate
            </button>
            <button
              type="button"
              className={`${buttonStyle} text-destructive`}
              onClick={props.remove}
            >
              Delete field
            </button>
          </div>
        </fieldset>
      )}
    </li>
  );
}

function Tag({ children }: { children: string }) {
  return (
    <span className="rounded-full border px-2 py-0.5 text-xs text-muted-foreground">
      {children}
    </span>
  );
}

interface SchemaProps {
  schema: JsonObject;
  path: JsonPath;
}

function TypeSelect({ schema, path }: SchemaProps) {
  const { edit } = useEditing();
  const shape = fieldShape(schema);
  if (shape.kind === "advanced") return null;
  return (
    <SelectField
      label="Type"
      value={shape.type}
      options={FIELD_TYPES}
      onChange={(type) => {
        const { schema: next, removed } = changeType(schema, type as FieldType);
        if (
          removed.length === 0 ||
          window.confirm(
            `Changing the type to ${type} removes these settings: ${removed.join(", ")}. Continue?`,
          )
        )
          edit(path, next);
      }}
    />
  );
}

function NullableCheck({ schema, path }: SchemaProps) {
  const { edit } = useEditing();
  const shape = fieldShape(schema);
  if (shape.kind === "advanced") return null;
  return (
    <CheckField
      label="Can be null"
      checked={shape.nullable}
      onChange={(checked) =>
        edit(path, setNullable(schema, shape.type, checked))
      }
    />
  );
}

/** Everything after the type, both for fields and for the items of a list. */
function Settings({
  schema,
  path,
  level,
}: {
  schema: unknown;
  path: JsonPath;
  level: number;
}) {
  const { edit } = useEditing();
  const shape = fieldShape(schema);
  if (shape.kind === "advanced" || !isJsonObject(schema))
    return (
      <JsonOnly path={path}>
        This part uses advanced JSON Schema settings.
      </JsonOnly>
    );
  const { type, nullable } = shape;
  const choices = hasChoices(type) ? choicesText(schema, type) : null;
  const limits = limitsOf(type).flatMap((limit) => {
    const value = limitText(schema, limit);
    return value === null ? [] : [{ limit, value }];
  });
  const { description = "" } = schema;
  return (
    <div className="space-y-4">
      {typeof description === "string" && (
        <TextField
          label="Description"
          value={description}
          onCommit={(text) =>
            edit([...path, "description"], text || undefined, true)
          }
        />
      )}
      {limits.length > 0 && (
        <div className="grid gap-4 sm:grid-cols-2">
          {limits.map(({ limit, value }) => (
            <TextField
              key={limit.key}
              label={limit.label}
              value={value}
              error={(text) => limitError(limit, text)}
              onCommit={(text) =>
                edit(path, setLimit(schema, limit, text), true)
              }
              suggestions={limit.key === "format" ? FORMATS : undefined}
              numeric={limit.value !== "text"}
              mono
            />
          ))}
        </div>
      )}
      {choices !== null && (
        <TextField
          label="Allowed values"
          hint="One per line. Leave empty to allow any value."
          value={choices}
          error={(text) => choicesError(text, type)}
          onCommit={(text) =>
            edit(path, setChoices(schema, type, nullable, text))
          }
          lines={3}
          lazy
          mono
        />
      )}
      {type === "array" && (
        <>
          <CheckField
            label="No repeated items"
            checked={schema.uniqueItems === true}
            onChange={(checked) =>
              edit([...path, "uniqueItems"], checked || undefined)
            }
          />
          <Nested title="Each item">
            <Items
              schema={schema.items}
              path={[...path, "items"]}
              level={level + 1}
            />
          </Nested>
        </>
      )}
      {type === "object" && (
        <Nested title="Fields of this object">
          {level < MAX_LEVEL ? (
            <FieldList schema={schema} path={path} level={level + 1} />
          ) : (
            <JsonOnly path={path}>
              This view stops at four levels of fields.
            </JsonOnly>
          )}
        </Nested>
      )}
      <HiddenSettings schema={schema} path={path} />
    </div>
  );
}

function Nested({
  title,
  children,
}: {
  title: string;
  children: React.ReactNode;
}) {
  return (
    <fieldset className="min-w-0 space-y-3 border-l-2 pl-4">
      <legend className="text-xs font-medium text-muted-foreground">
        {title}
      </legend>
      {children}
    </fieldset>
  );
}

function Items({
  schema,
  path,
  level,
}: {
  schema: unknown;
  path: JsonPath;
  level: number;
}) {
  const { edit } = useEditing();
  if (schema === undefined)
    return (
      <Note>
        <span>Items can have any value.</span>
        <button
          type="button"
          className={buttonStyle}
          onClick={() => edit(path, { type: "string" })}
        >
          Choose a type
        </button>
      </Note>
    );
  return (
    <div className="space-y-4">
      {isJsonObject(schema) && fieldShape(schema).kind === "simple" && (
        <div className="grid items-end gap-4 sm:grid-cols-2">
          <TypeSelect schema={schema} path={path} />
          <NullableCheck schema={schema} path={path} />
        </div>
      )}
      <Settings schema={schema} path={path} level={level} />
    </div>
  );
}
