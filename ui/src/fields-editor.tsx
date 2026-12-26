import { ArrowDown, ArrowUp, ChevronRight } from "lucide-react";
import { createContext, use, useEffect, useRef, useState } from "react";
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

interface Editing {
  /** Replaces one part of the definition. */
  edit: (path: JsonPath, next: unknown, typing?: boolean) => void;
  openJson: (path: JsonPath) => void;
}
const EditingContext = createContext<Editing | null>(null);
function useEditing(): Editing {
  const editing = use(EditingContext);
  if (!editing) throw new Error("Editing context is missing");
  return editing;
}

export function FieldsEditor({
  definition,
  isNew,
  onChange,
  openJson,
}: {
  definition: JsonObject;
  isNew: boolean;
  onChange: (next: unknown, typing: boolean) => void;
  openJson: (path: JsonPath) => void;
}) {
  const schema = definition.schema;
  const others = Object.keys(definition).filter(
    (key) => key !== "name" && key !== "schema",
  );
  return (
    <EditingContext
      value={{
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
        {others.length > 0 && (
          <p className="text-sm text-muted-foreground">
            Only in the JSON view: {others.join(", ")}. If they use a field that
            you rename or delete, update them there.
          </p>
        )}
      </div>
    </EditingContext>
  );
}

function JsonOnly({ path, children }: { path: JsonPath; children: string }) {
  const { openJson } = useEditing();
  return (
    <Note>
      <span>{children}</span>
      <button
        type="button"
        className={buttonStyle}
        onClick={() => openJson(path)}
      >
        Edit in JSON
      </button>
    </Note>
  );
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
  const { edit } = useEditing();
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
                edit(path, renameField(schema, field.name, name));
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
                edit(path, removeField(schema, field.name));
                setOpen(null);
                setFocus("button");
              }}
              first={index === 0}
              last={index === fields.length - 1}
              others={fields
                .filter((item) => item !== field)
                .map((item) => item.name)}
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
  others: string[];
  toggle: () => void;
  rename: (name: string) => void;
  move: (step: -1 | 1) => void;
  duplicate: () => void;
  remove: () => void;
}

function FieldRow(props: FieldRowProps) {
  const { field, schema, path, level, open } = props;
  const { edit } = useEditing();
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
              error={(name) => fieldNameError(name, props.others, level)}
              onCommit={props.rename}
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
