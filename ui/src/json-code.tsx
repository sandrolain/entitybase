import { memo } from "react";

const TOKEN =
  /("(?:\\.|[^"\\])*")(\s*:)?|(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)|\b(true|false|null)\b/g;

// Beyond this size the many colored elements would slow the page down.
export const highlightLimit = 100_000;

export interface JsonToken {
  text: string;
  className?: string;
}

/** Splits formatted JSON into colored and plain parts, keeping every character. */
export function jsonTokens(json: string): JsonToken[] {
  if (json.length > highlightLimit) return [{ text: json }];
  const tokens: JsonToken[] = [];
  let end = 0;
  for (const match of json.matchAll(TOKEN)) {
    const [, string, colon, number] = match;
    const text = string ?? match[0];
    if (match.index > end) tokens.push({ text: json.slice(end, match.index) });
    let className = "text-code-literal";
    if (string) className = colon ? "text-code-key" : "text-code-string";
    else if (number) className = "text-code-number";
    tokens.push({ text, className });
    end = match.index + text.length;
  }
  if (end < json.length) tokens.push({ text: json.slice(end) });
  return tokens;
}

export const JsonCode = memo(function JsonCode({ json }: { json: string }) {
  return (
    <code>
      {jsonTokens(json).map(({ text, className }, key) =>
        className ? (
          // By position, so that typing updates elements instead of replacing them.
          // biome-ignore lint/suspicious/noArrayIndexKey: tokens have no state.
          <span key={key} className={className}>
            {text}
          </span>
        ) : (
          text
        ),
      )}
    </code>
  );
});
