import { beforeEach, describe, expect, it, vi } from "vitest";
import { resetCallbackForTests } from "../auth";
import { ApiError, UnreachableError } from "../request";
import {
  getSecrets,
  removeSecret,
  revealSecret,
  SecretResponseError,
  secretErrorText,
  setSecret,
} from "./secrets-api";

const options = { authDisabled: true };
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status });
const fetchWith = (...answers: Response[]) =>
  vi.fn().mockImplementation(async () => answers.shift());

const SET_ITEM = {
  field: "token",
  set: true,
  mode: "server",
  stored_mode: "server",
  updated_at: "2026-02-01T10:00:00Z",
};
const CLIENT_ITEM = {
  field: "key",
  set: true,
  mode: "client",
  stored_mode: "client",
  updated_at: "2026-02-02T10:00:00Z",
  recovery: "hpke:r1",
  recipients: ["hpke:r1", "hpke:r2"],
};

beforeEach(() => {
  resetCallbackForTests();
  vi.unstubAllGlobals();
});

describe("secrets list", () => {
  it("parses set and unset fields", async () => {
    vi.stubGlobal(
      "fetch",
      fetchWith(
        json(200, {
          items: [
            SET_ITEM,
            CLIENT_ITEM,
            { field: "new", set: false, mode: "server" },
          ],
        }),
      ),
    );
    await expect(getSecrets("tasks", "42", options)).resolves.toEqual([
      SET_ITEM,
      CLIENT_ITEM,
      { field: "new", set: false, mode: "server" },
    ]);
    expect(fetch).toHaveBeenCalledWith(
      "/api/v1/entities/tasks/42/secrets",
      expect.objectContaining({ method: "GET" }),
    );
  });

  it.each([
    ["a non-array list", { items: "token" }],
    ["an unknown mode", { items: [{ ...SET_ITEM, mode: "vault" }] }],
    [
      "a set field without a time",
      { items: [{ ...SET_ITEM, updated_at: undefined }] },
    ],
    ["an invalid time", { items: [{ ...SET_ITEM, updated_at: "soon" }] }],
    [
      "a set field without its stored mode",
      { items: [{ ...SET_ITEM, stored_mode: undefined }] },
    ],
    [
      "an unset field that carries a time",
      {
        items: [
          {
            field: "new",
            set: false,
            mode: "server",
            updated_at: "2026-02-01T10:00:00Z",
          },
        ],
      },
    ],
    ["an empty reader", { items: [{ ...CLIENT_ITEM, recipients: [""] }] }],
    ["an empty field name", { items: [{ ...SET_ITEM, field: "" }] }],
    ["a boolean that is not one", { items: [{ ...SET_ITEM, set: "yes" }] }],
    ["two entries for one field", { items: [SET_ITEM, { ...SET_ITEM }] }],
  ])("refuses %s", async (_name, body) => {
    vi.stubGlobal("fetch", fetchWith(json(200, body)));
    const error = await getSecrets("tasks", "42", options).catch(
      (failure: unknown) => failure,
    );
    expect(error).toBeInstanceOf(SecretResponseError);
    expect(secretErrorText(error)).toBe(
      "The server sent an answer that could not be read.",
    );
  });
});

describe("secret requests", () => {
  it("sends the revision with a write and no value in the path", async () => {
    const fetcher = fetchWith(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetcher);
    await setSecret("tasks", "4 2", "token", 7, "s3cret", options);
    const [path, init] = fetcher.mock.calls[0] ?? [];
    expect(path).toBe("/api/v1/entities/tasks/4%202/secrets/token");
    expect(init).toMatchObject({ method: "PUT", body: '{"value":"s3cret"}' });
    expect(new Headers(init.headers).get("If-Match")).toBe('"7"');
    expect(path).not.toContain("s3cret");
  });

  it("removes a field with the revision", async () => {
    const fetcher = fetchWith(new Response(null, { status: 204 }));
    vi.stubGlobal("fetch", fetcher);
    await removeSecret("tasks", "42", "token", 9, options);
    const [path, init] = fetcher.mock.calls[0] ?? [];
    expect(path).toBe("/api/v1/entities/tasks/42/secrets/token");
    expect(init).toMatchObject({ method: "DELETE" });
    expect(new Headers(init.headers).get("If-Match")).toBe('"9"');
  });

  it("refuses a write answer that carries a body", async () => {
    vi.stubGlobal("fetch", fetchWith(json(200, { value: "x" })));
    await expect(
      removeSecret("tasks", "42", "token", 9, options),
    ).rejects.toBeInstanceOf(SecretResponseError);
  });

  it("reads a revealed value only in the expected shape", async () => {
    const fetcher = fetchWith(json(200, { value: "s3cret" }));
    vi.stubGlobal("fetch", fetcher);
    await expect(revealSecret("tasks", "42", "token", options)).resolves.toBe(
      "s3cret",
    );
    expect(fetcher.mock.calls[0]?.[0]).toBe(
      "/api/v1/entities/tasks/42/secrets/token/reveal",
    );
    expect(fetcher.mock.calls[0]?.[1]).toMatchObject({ method: "POST" });

    for (const body of [
      { value: 3 },
      { value: "s3cret", sealed: {} },
      { sealed: {}, tenant: "" },
    ]) {
      vi.stubGlobal("fetch", fetchWith(json(200, body)));
      await expect(
        revealSecret("tasks", "42", "token", options),
      ).rejects.toBeInstanceOf(SecretResponseError);
    }
  });

  it("refuses names that could change the path", async () => {
    await expect(
      revealSecret("../tasks", "42", "token", options),
    ).rejects.toThrow("Invalid entity name");
    await expect(
      revealSecret("tasks", "a/b", "token", options),
    ).rejects.toThrow("Invalid record ID");
    await expect(revealSecret("tasks", "42", "", options)).rejects.toThrow(
      "Invalid secret field",
    );
  });
});

describe("secret error texts", () => {
  it.each([
    [403, "You do not have permission for this secret."],
    [
      404,
      "The record or this secret was not found. Reload the record and try again.",
    ],
    [409, "The record is not in a state that allows this change."],
    [412, "The record changed after it was loaded. Reload it and try again."],
    [413, "The value is larger than this field allows."],
    [422, "The server did not accept the value. Check it and try again."],
    [
      503,
      "The key for this secret is not available right now. Try again later.",
    ],
    [500, "The request failed. Try again."],
  ])("explains status %i", (status, text) => {
    const response = new Response(null, { status });
    expect(secretErrorText(new ApiError(response, "Server title"))).toBe(text);
  });

  it("does not repeat the server wording or any value", () => {
    const response = new Response(null, { status: 422 });
    const text = secretErrorText(new ApiError(response, "s3cret leaked"));
    expect(text).not.toContain("s3cret");
  });

  it("explains a lost connection without details", () => {
    expect(secretErrorText(new TypeError("Failed to fetch s3cret"))).toBe(
      "The request could not be completed. Check your connection and try again.",
    );
    const text = secretErrorText(
      new UnreachableError(new TypeError("Failed to fetch s3cret")),
    );
    expect(text).toContain("sign in again from another tab");
    expect(text).not.toContain("s3cret");
  });
});
