import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { highlightLimit, JsonCode, jsonTokens } from "./json-code";

afterEach(cleanup);

const kinds = (json: string) =>
  jsonTokens(json)
    .filter((token) => token.className)
    .map(({ text, className }) => [
      text,
      className?.replace("text-code-", "") ?? "",
    ]);

describe("jsonTokens", () => {
  it("tells keys, strings, numbers and literals apart", () => {
    expect(kinds('{"a": "b", "n": -1.5e+3, "t": true, "z": null}')).toEqual([
      ['"a"', "key"],
      ['"b"', "string"],
      ['"n"', "key"],
      ["-1.5e+3", "number"],
      ['"t"', "key"],
      ["true", "literal"],
      ['"z"', "key"],
      ["null", "literal"],
    ]);
  });

  it("does not look inside strings", () => {
    const value = 'say \\"x\\": 1, true \\\\';
    expect(kinds(`["${value}", 2]`)).toEqual([
      [`"${value}"`, "string"],
      ["2", "number"],
    ]);
  });

  it("keeps every character, also above the size limit", () => {
    const large = JSON.stringify(Array(highlightLimit).fill(1));
    for (const json of ["{}", JSON.stringify({ a: [1, "è"] }, null, 2), large])
      expect(
        jsonTokens(json)
          .map((token) => token.text)
          .join(""),
      ).toBe(json);
    expect(jsonTokens(large)).toHaveLength(1);
  });
});

describe("JsonCode", () => {
  it("renders HTML in values as text", () => {
    const json = '{"note": "<img src=x>"}';
    const { container } = render(<JsonCode json={json} />);
    expect(container.textContent).toBe(json);
    expect(container.querySelector("img")).toBeNull();
  });
});
