import {
  type ReactNode,
  type Ref,
  useEffect,
  useId,
  useRef,
  useState,
} from "react";
import { Select } from "./select";

export const buttonStyle =
  "inline-flex min-h-9 items-center justify-center gap-2 rounded-md border bg-card px-3 text-sm font-medium hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";
export const controlStyle =
  "w-full rounded-md border bg-background px-3 py-1.5 text-sm outline-none focus-visible:ring-2 focus-visible:ring-ring aria-invalid:border-destructive";

interface TextFieldProps {
  ref?: Ref<HTMLInputElement & HTMLTextAreaElement>;
  label: string;
  value: string;
  onCommit: (text: string) => void;
  error?: (text: string) => string | null;
  hint?: string;
  /** Waits for Enter or for the focus to leave, instead of every key. */
  lazy?: boolean;
  lines?: number;
  suggestions?: string[];
  mono?: boolean;
  numeric?: boolean;
  /** Tells whether a wrong text is on screen, for forms that must not save. */
  onValidity?: (valid: boolean) => void;
}

/** Keeps a wrong text on screen without passing it on. */
export function TextField({
  ref,
  label,
  value,
  onCommit,
  error,
  hint,
  lazy = false,
  lines,
  suggestions,
  mono = false,
  numeric = false,
  onValidity,
}: TextFieldProps) {
  const id = useId();
  const [draft, setDraft] = useState(value);
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    setSeen(value);
    setDraft(value);
  }
  const message = draft === value ? null : (error?.(draft) ?? null);
  const valid = message === null;
  const validity = useRef(onValidity);
  validity.current = onValidity;
  useEffect(() => {
    validity.current?.(valid);
    return () => validity.current?.(true);
  }, [valid]);
  const commit = () => {
    if (draft !== value && !message) onCommit(draft);
  };
  const shared = {
    ref,
    id,
    value: draft,
    "aria-invalid": message !== null,
    "aria-describedby": message || hint ? `${id}-note` : undefined,
    onBlur: lazy ? commit : undefined,
    spellCheck: false,
    autoComplete: "off",
    className: `${controlStyle} ${mono ? "font-mono" : ""}`,
  };
  const change = (text: string) => {
    setDraft(text);
    if (!lazy && text !== value && !error?.(text)) onCommit(text);
  };
  return (
    <div className="min-w-0 space-y-1">
      <label htmlFor={id} className="text-xs font-medium text-muted-foreground">
        {label}
      </label>
      {lines ? (
        <textarea
          {...shared}
          rows={lines}
          onChange={(event) => change(event.target.value)}
        />
      ) : (
        <input
          {...shared}
          type="text"
          inputMode={numeric ? "decimal" : undefined}
          list={suggestions && `${id}-list`}
          onChange={(event) => change(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Enter") commit();
            else if (event.key === "Escape") setDraft(value);
          }}
        />
      )}
      {suggestions && (
        <datalist id={`${id}-list`}>
          {suggestions.map((item) => (
            <option key={item} value={item} />
          ))}
        </datalist>
      )}
      {(message || hint) && (
        <p
          id={`${id}-note`}
          role={message ? "alert" : undefined}
          className={`text-xs ${message ? "text-destructive" : "text-muted-foreground"}`}
        >
          {message ? `${message}. Not applied.` : hint}
        </p>
      )}
    </div>
  );
}

export function SelectField({
  label,
  value,
  options,
  labels,
  onChange,
}: {
  label: string;
  value: string;
  options: readonly string[];
  labels?: Record<string, string>;
  onChange: (value: string) => void;
}) {
  const id = useId();
  return (
    <div className="min-w-0 space-y-1">
      <label htmlFor={id} className="text-xs font-medium text-muted-foreground">
        {label}
      </label>
      <Select
        id={id}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        className={controlStyle}
      >
        {options.map((option) => (
          <option key={option} value={option}>
            {labels && Object.hasOwn(labels, option) ? labels[option] : option}
          </option>
        ))}
      </Select>
    </div>
  );
}

export function CheckField({
  label,
  checked,
  onChange,
}: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <label className="inline-flex min-h-9 items-center gap-2 text-sm">
      <input
        type="checkbox"
        checked={checked}
        onChange={(event) => onChange(event.target.checked)}
        className="size-4 accent-primary"
      />
      {label}
    </label>
  );
}

export function Note({ children }: { children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center gap-3 text-sm text-muted-foreground">
      {children}
    </div>
  );
}
