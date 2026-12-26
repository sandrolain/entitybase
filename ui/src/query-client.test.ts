import { expect, it } from "vitest";
import { parseJson } from "./json";
import { createQueryClient } from "./query-client";

it("keeps exact numbers when a query is updated", () => {
  const client = createQueryClient();
  const key = ["definition"];
  client.setQueryData(key, parseJson('{"a":{"maximum":9007199254740993}}'));
  const updated = '{"a":{"maximum":9007199254740995},"b":1.0}';
  client.setQueryData(key, parseJson(updated));
  expect(JSON.stringify(client.getQueryData(key))).toBe(updated);
});
