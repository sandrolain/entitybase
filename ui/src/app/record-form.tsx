import { useEffect, useId, useRef, useState } from "react";
import {
  CheckField,
  controlStyle,
  SelectField,
  TextField,
} from "../form-controls";
import { parseJson } from "../json";
import type { EntityMetadata } from "./data-api";
import { object } from "./data-api";
import { RelationField } from "./relation-picker";

type Schema = Record<string, unknown>;
const NUMBER = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?$/;
const INTEGER = /^-?(?:0|[1-9]\d*)$/;
const numberProblem = (text: string, type: unknown) =>
  type === "integer"
    ? INTEGER.test(text)
      ? null
      : "Enter a whole number"
    : NUMBER.test(text)
      ? null
      : "Enter a number";
/** An empty text clears the field, so it is always accepted. */
const dateProblem = (text: string, format: unknown) => {
  if (!text) return null;
  if (format === "date")
    return /^\d{4}-\d{2}-\d{2}$/.test(text) &&
      !Number.isNaN(Date.parse(`${text}T00:00:00Z`))
      ? null
      : "Enter a valid date";
  return /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/.test(
    text,
  ) && !Number.isNaN(Date.parse(text))
    ? null
    : "Enter a valid date and time";
};
const listLines = (text: string) =>
  text.split("\n").filter((line) => line !== "");
const listProblem = (text: string, type: unknown) => {
  for (const line of listLines(text)) {
    if (type === "boolean" && line !== "true" && line !== "false")
      return `"${line}" is not true or false`;
    if ((type === "integer" || type === "number") && numberProblem(line, type))
      return `"${line}" is not a ${type === "integer" ? "whole " : ""}number`;
  }
  return null;
};
export const numberText = (value: unknown) => {
  if (value && typeof value === "object") {
    try {
      return JSON.stringify(value) ?? "";
    } catch {
      return "";
    }
  }
  return String(value);
};
const simple = (schema: Schema) =>
  ["string", "integer", "number", "boolean"].includes(String(schema.type));

export function RecordForm({
  metadata,
  value,
  onChange,
  errors = {},
  readOnly = false,
  authDisabled = false,
  onValidity,
}: {
  metadata: EntityMetadata;
  value: Record<string, unknown>;
  onChange: (value: Record<string, unknown>) => void;
  errors?: Record<string, string>;
  readOnly?: boolean;
  authDisabled?: boolean;
  onValidity?: (valid: boolean) => void;
}) {
  const validity = useRef<Record<string, boolean>>({});
  const report = (path: string, valid: boolean) => {
    if (validity.current[path] !== valid) {
      validity.current[path] = valid;
      onValidity?.(Object.values(validity.current).every(Boolean));
    }
  };
  useEffect(() => {
    onValidity?.(Object.values(validity.current).every(Boolean));
  }, [onValidity]);
  const schema = object(metadata.schema) ? metadata.schema : {};
  const properties = object(schema.properties) ? schema.properties : {};
  const order = [
    ...metadata.display.order.filter((key) => Object.hasOwn(properties, key)),
    ...Object.keys(properties).filter(
      (key) => !metadata.display.order.includes(key),
    ),
  ];
  return (
    <div className="space-y-4">
      {order
        .filter(
          (key) =>
            !metadata.files.some((item) => item.field === key) &&
            !metadata.secrets.some((item) => item.field === key),
        )
        .map((key) => (
          <Field
            key={key}
            name={key}
            schema={properties[key] as Schema}
            required={
              Array.isArray(schema.required) && schema.required.includes(key)
            }
            value={value[key]}
            present={Object.hasOwn(value, key)}
            path={`/${key}`}
            onChange={(next) => {
              const updated = { ...value };
              if (next === undefined) delete updated[key];
              else updated[key] = next;
              onChange(updated);
            }}
            errors={errors}
            metadata={metadata}
            readOnly={readOnly}
            authDisabled={authDisabled}
            report={report}
          />
        ))}
    </div>
  );
}

function Field({
  name,
  schema,
  required = false,
  value,
  present,
  path,
  onChange,
  errors,
  metadata,
  readOnly = false,
  authDisabled = false,
  report,
}: {
  name: string;
  schema: Schema;
  required?: boolean;
  value: unknown;
  present: boolean;
  path: string;
  onChange: (value: unknown) => void;
  errors: Record<string, string>;
  metadata: EntityMetadata;
  readOnly?: boolean;
  authDisabled?: boolean;
  report: (path: string, valid: boolean) => void;
}) {
  const error = Object.entries(errors).find(
    ([key]) => key === path || key.startsWith(`${path}/`),
  )?.[1];
  const isReadOnly = readOnly || schema.readOnly === true;
  const label = `${name}${required ? " *" : ""}`;
  const relation = metadata.relations.find(
    (item) => item.field === path.slice(1),
  );
  if (isReadOnly)
    return (
      <div className="space-y-1">
        <p className="text-xs font-medium text-muted-foreground">
          {label} · read only
        </p>
        <pre className="overflow-auto rounded border bg-muted p-2 text-xs">
          {typeof value === "number" || (value && typeof value === "object")
            ? numberText(value)
            : String(value ?? "")}
        </pre>
      </div>
    );
  if (relation)
    return (
      <div className="space-y-1">
        <RelationField
          name={label}
          entity={relation.entity}
          accessible={relation.accessible}
          value={value as string | string[]}
          many={relation.kind === "many"}
          authDisabled={authDisabled}
          onChange={onChange}
        />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    );
  const enumValues = Array.isArray(schema.enum) ? schema.enum : null;
  const options = enumValues?.map(numberText) ?? null;
  if (options)
    return (
      <div className="space-y-1">
        <SelectField
          label={label}
          value={present ? numberText(value) : ""}
          options={["", ...options]}
          onChange={(next) => {
            if (next === "") onChange(undefined);
            else
              onChange(enumValues?.find((item) => numberText(item) === next));
          }}
        />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    );
  if (schema.type === "boolean")
    return (
      <div className="space-y-1">
        <CheckField
          label={label}
          checked={value === true}
          onChange={(checked) => onChange(checked)}
        />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
        {!required && present && (
          <button
            type="button"
            className="text-xs underline"
            onClick={() => onChange(undefined)}
          >
            Clear
          </button>
        )}
      </div>
    );
  if (schema.type === "string") {
    const long = Number(schema.maxLength) > 160 || schema.format === "markdown";
    return (
      <div className="space-y-1">
        <TextField
          label={label}
          value={typeof value === "string" ? value : ""}
          lines={long ? 5 : undefined}
          error={
            schema.format === "date" || schema.format === "date-time"
              ? (text) => dateProblem(text, schema.format)
              : undefined
          }
          onValidity={(valid) => report(path, valid)}
          onCommit={(text) =>
            onChange(text || (required && !schema.format) ? text : undefined)
          }
        />
        <FormatHint schema={schema} />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    );
  }
  if (schema.type === "integer" || schema.type === "number")
    return (
      <div className="space-y-1">
        <TextField
          label={label}
          value={present ? numberText(value) : ""}
          numeric
          error={(text) =>
            text === "" ? null : numberProblem(text, schema.type)
          }
          onValidity={(valid) => report(path, valid)}
          onCommit={(text) => onChange(text ? parseJson(text) : undefined)}
        />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    );
  if (schema.type === "array" && object(schema.items) && simple(schema.items)) {
    const items = Array.isArray(value) ? value : [];
    const itemType = (schema.items as Schema).type;
    if (
      items.some(
        (item) =>
          item === "" || (typeof item === "string" && item.includes("\n")),
      )
    )
      return (
        <JsonField
          name={label}
          value={value}
          present={present}
          onChange={onChange}
          error={error}
          path={path}
          report={report}
        />
      );
    return (
      <div className="space-y-2">
        <TextField
          label={`${label} · one item per line`}
          value={items.map(numberText).join("\n")}
          lines={4}
          error={(text) => listProblem(text, itemType)}
          onValidity={(valid) => report(path, valid)}
          onCommit={(text) =>
            onChange(
              listLines(text).map((line) =>
                itemType === "string" ? line : parseJson(line),
              ),
            )
          }
        />
        {error && (
          <p role="alert" className="text-xs text-destructive">
            {error}
          </p>
        )}
      </div>
    );
  }
  if (
    schema.type === "object" &&
    object(schema.properties) &&
    Object.values(schema.properties).every(
      (item) => object(item) && simple(item),
    )
  ) {
    const nested = object(value) ? value : {};
    return (
      <fieldset className="space-y-3 rounded-md border p-3">
        <legend className="px-1 text-sm font-medium">{label}</legend>
        {Object.entries(schema.properties).map(([key, child]) => (
          <Field
            key={key}
            name={key}
            schema={child as Schema}
            required={
              Array.isArray(schema.required) && schema.required.includes(key)
            }
            value={nested[key]}
            present={Object.hasOwn(nested, key)}
            path={`${path}/${key}`}
            onChange={(next) => {
              const updated = { ...nested };
              if (next === undefined) delete updated[key];
              else updated[key] = next;
              onChange(Object.keys(updated).length ? updated : undefined);
            }}
            errors={errors}
            metadata={metadata}
            readOnly={readOnly}
            authDisabled={authDisabled}
            report={report}
          />
        ))}
      </fieldset>
    );
  }
  return (
    <JsonField
      name={label}
      value={value}
      present={present}
      onChange={onChange}
      error={error}
      path={path}
      report={report}
    />
  );
}

function FormatHint({ schema }: { schema: Schema }) {
  return schema.format === "date" || schema.format === "date-time" ? (
    <p className="text-xs text-muted-foreground">
      {schema.format === "date-time"
        ? "Keep the RFC 3339 offset, such as +02:00."
        : "Use YYYY-MM-DD."}
    </p>
  ) : null;
}

function JsonField({
  name,
  value,
  present,
  onChange,
  error,
  path,
  report,
}: {
  name: string;
  value: unknown;
  present: boolean;
  onChange: (value: unknown) => void;
  error?: string;
  path: string;
  report: (path: string, valid: boolean) => void;
}) {
  const formatted = present ? JSON.stringify(value, null, 2) : "";
  const [text, setText] = useState(formatted);
  const [seen, setSeen] = useState(formatted);
  const [typed, setTyped] = useState(formatted);
  const [problem, setProblem] = useState("");
  if (formatted !== seen) {
    setSeen(formatted);
    // Keep the text as typed: only a change from outside rewrites it.
    if (formatted !== typed) {
      setText(formatted);
      setProblem("");
    }
  }
  const validity = useRef(report);
  validity.current = report;
  useEffect(() => {
    validity.current(path, problem === "");
    return () => validity.current(path, true);
  }, [path, problem]);
  const id = useId();
  return (
    <div className="space-y-1">
      <label htmlFor={id} className="text-xs font-medium text-muted-foreground">
        {name} · JSON
      </label>
      <textarea
        id={id}
        aria-invalid={Boolean(problem || error)}
        aria-describedby={problem || error ? `${id}-note` : undefined}
        className={`${controlStyle} min-h-28 font-mono`}
        value={text}
        onChange={(event) => {
          setText(event.target.value);
          let next: unknown;
          try {
            next = event.target.value.trim()
              ? parseJson(event.target.value)
              : undefined;
          } catch {
            setProblem("Enter valid JSON.");
            return;
          }
          setProblem("");
          setTyped(next === undefined ? "" : JSON.stringify(next, null, 2));
          onChange(next);
        }}
      />
      {(problem || error) && (
        <p id={`${id}-note`} role="alert" className="text-xs text-destructive">
          {problem || error}
        </p>
      )}
    </div>
  );
}
