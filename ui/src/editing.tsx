import { createContext, use } from "react";
import type { OtherEntity } from "./field-references";
import { buttonStyle, Note } from "./form-controls";
import type { JsonObject, JsonPath } from "./json-document";

export interface Editing {
  definition: JsonObject;
  isNew: boolean;
  /** Published entities, or null while they are not known. */
  entities: OtherEntity[] | null;
  replace: (next: JsonObject) => void;
  /** Replaces one part of the definition. */
  edit: (path: JsonPath, next: unknown, typing?: boolean) => void;
  openJson: (path: JsonPath) => void;
}
export const EditingContext = createContext<Editing | null>(null);

export function useEditing(): Editing {
  const editing = use(EditingContext);
  if (!editing) throw new Error("Editing context is missing");
  return editing;
}

export function JsonOnly({
  path,
  children,
}: {
  path: JsonPath;
  children: string;
}) {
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
