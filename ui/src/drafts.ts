import { LAST_SIGN_OUT_KEY } from "./auth";

const PREFIX = "entitybase.draft.";

export interface Draft {
  text: string;
  /** The published version the text started from; 0 for a new entity. */
  base: number;
  savedAt: string;
}

// The subject is part of the key: a draft is offered only to its author.
function draftKey(subject: string, entity: string | null): string {
  return PREFIX + JSON.stringify([subject, entity]);
}

export function readDraft(
  subject: string,
  entity: string | null,
): Draft | null {
  try {
    const value = JSON.parse(
      sessionStorage.getItem(draftKey(subject, entity)) ?? "null",
    ) as Partial<Draft> | null;
    if (
      typeof value?.text !== "string" ||
      !Number.isSafeInteger(value.base) ||
      typeof value.savedAt !== "string" ||
      Number.isNaN(Date.parse(value.savedAt))
    )
      return null;
    // A tab that showed another site did not hear about the sign-out.
    const signedOut = Number(localStorage.getItem(LAST_SIGN_OUT_KEY));
    if (Date.parse(value.savedAt) <= signedOut) {
      removeDraft(subject, entity);
      return null;
    }
    return value as Draft;
  } catch {
    return null;
  }
}

/** Returns false when the browser refuses to store the draft. */
export function writeDraft(
  subject: string,
  entity: string | null,
  draft: Draft,
): boolean {
  try {
    sessionStorage.setItem(draftKey(subject, entity), JSON.stringify(draft));
    return true;
  } catch {
    return false;
  }
}

export function removeDraft(subject: string, entity: string | null): void {
  try {
    sessionStorage.removeItem(draftKey(subject, entity));
  } catch {
    // Without storage there is no draft to remove.
  }
}

function draftKeys(): string[] {
  try {
    return Object.keys(sessionStorage).filter((key) => key.startsWith(PREFIX));
  } catch {
    return [];
  }
}

export function hasDrafts(): boolean {
  return draftKeys().length > 0;
}

export function clearDrafts(): void {
  for (const key of draftKeys()) sessionStorage.removeItem(key);
}
