import { useState } from "react";
import { ApiError, type ApiOptions } from "./api";
import {
  apiCheck,
  apiGetPublished,
  apiPublish,
  type Findings,
  isRefusal,
  layout,
  needsForce,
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
  | ({ kind: "unknown" } & Attempt)
  /** The text of a lost answer is published, but the draft went on. */
  | { kind: "superseded"; name: string; version: number };

/** What was sent, because the page can change before the answer is known. */
interface Attempt {
  name: string;
  text: string;
  base: number;
  invalid: number;
}

interface Options {
  /** The published entity, or null for a new one. */
  entity: string | null;
  name: string;
  text: string;
  base: number;
  request: ApiOptions;
  /** Receives what is published now, when it is not our text. */
  onCurrent: (current: Published) => void;
  onForbidden: () => void;
  onPublished: (version: number, sent: Attempt) => void;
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

  /** The role can be lost during the session. */
  function noticeRefusal(error: unknown) {
    if (error instanceof ApiError && error.status === 403)
      options.onForbidden();
  }

  async function check() {
    setBusy("check");
    try {
      const findings = await apiCheck({ name, text, base }, request);
      setOutcome({ kind: "checked", text, base, findings });
    } catch (error) {
      if (error instanceof ApiError && error.status === 412) {
        await reconcile({ name, text, base, invalid: 0 }, true);
        return;
      }
      noticeRefusal(error);
      setOutcome({ kind: "refused", action: "check", text, base, error });
    }
    setBusy(null);
  }

  /** Compares the published version with the text that was sent. */
  async function reconcile(sent: Attempt, overtaken: boolean) {
    setBusy("read");
    try {
      const current = await apiGetPublished(sent.name, request);
      const newer = current !== null && current.version > sent.base;
      const ours = newer && current.text === layout(sent.text);
      if (ours && text === sent.text) {
        options.onPublished(current.version, sent);
        return;
      }
      if (current && entity !== null) options.onCurrent(current);
      if (ours) {
        const { version } = current;
        setOutcome({ kind: "superseded", name: sent.name, version });
        setBusy(null);
        return;
      }
      setOutcome({ kind: overtaken || newer ? "overtaken" : "not-published" });
    } catch {
      setOutcome({ kind: "unknown", ...sent });
    }
    setBusy(null);
  }

  async function publish() {
    if (!checked) return;
    const sent = { name, text, base, invalid: checked.count };
    setBusy("publish");
    try {
      const version = await apiPublish(
        { name, text, base, force: needsForce(checked) },
        request,
      );
      options.onPublished(version, sent);
    } catch (error) {
      if (!isRefusal(error)) await reconcile(sent, false);
      else if (error.status === 412) await reconcile(sent, true);
      else {
        noticeRefusal(error);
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
      if (outcome?.kind === "unknown") {
        const { name, text, base, invalid } = outcome;
        void reconcile({ name, text, base, invalid }, false);
      }
    },
  };
}
export type Publishing = ReturnType<typeof usePublishing>;
