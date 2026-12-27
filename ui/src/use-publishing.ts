import { useState } from "react";
import type { ApiOptions } from "./api";
import {
  apiCheck,
  apiGetPublished,
  apiPublish,
  type Findings,
  isRefusal,
  layout,
  type Published,
} from "./publish-api";

export type Outcome =
  | { kind: "checked"; text: string; base: number; findings: Findings }
  | {
      kind: "refused";
      action: "check" | "publish";
      text: string;
      base: number;
      error: unknown;
    }
  /** Somebody published first: nothing of ours was written. */
  | { kind: "overtaken" }
  /** No answer, and the server says that nothing was published. */
  | { kind: "not-published" }
  /** No answer, and no way to know yet what the server did. */
  | { kind: "unknown"; text: string };

interface Options {
  /** The published entity, or null for a new one. */
  entity: string | null;
  name: string;
  text: string;
  base: number;
  request: ApiOptions;
  /** Receives what is published now, when it is not our text. */
  onCurrent: (current: Published) => void;
  onPublished: (version: number, invalid: number) => void;
}

export function usePublishing(options: Options) {
  const { entity, name, text, base, request } = options;
  const [busy, setBusy] = useState<"check" | "publish" | "read" | null>(null);
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const checked =
    outcome?.kind === "checked" &&
    outcome.text === text &&
    outcome.base === base
      ? outcome.findings
      : null;

  async function check() {
    setBusy("check");
    try {
      const findings = await apiCheck(name, text, request);
      setOutcome({ kind: "checked", text, base, findings });
    } catch (error) {
      setOutcome({ kind: "refused", action: "check", text, base, error });
    }
    setBusy(null);
  }

  /** Compares the published version with the text that was sent. */
  async function reconcile(sent: string, overtaken: boolean, invalid: number) {
    setBusy("read");
    try {
      const current = await apiGetPublished(name, request);
      if (current && current.version > base && current.text === layout(sent)) {
        options.onPublished(current.version, invalid);
        return;
      }
      if (current && entity !== null) options.onCurrent(current);
      const newer = current !== null && current.version > base;
      setOutcome({ kind: overtaken || newer ? "overtaken" : "not-published" });
    } catch {
      setOutcome({ kind: "unknown", text: sent });
    }
    setBusy(null);
  }

  async function publish() {
    if (!checked) return;
    const { count } = checked;
    setBusy("publish");
    try {
      const version = await apiPublish(
        { name, text, base, force: count > 0 },
        request,
      );
      options.onPublished(version, count);
    } catch (error) {
      if (!isRefusal(error)) await reconcile(text, false, count);
      else if (error.status === 412) await reconcile(text, true, count);
      else {
        setOutcome({ kind: "refused", action: "publish", text, base, error });
        setBusy(null);
      }
    }
  }

  return {
    busy,
    outcome,
    checked,
    check: () => void check(),
    publish: () => void publish(),
    /** Asks again what is published, after an answer was lost. */
    read: () => {
      if (outcome?.kind === "unknown") void reconcile(outcome.text, false, 0);
    },
  };
}
export type Publishing = ReturnType<typeof usePublishing>;
