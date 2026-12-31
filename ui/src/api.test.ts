import type { UserManager } from "oidc-client-ts";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  ApiError,
  apiGet,
  apiGetCaller,
  apiGetEntities,
  apiWrite,
  queryRetry,
  queryRetryDelay,
  UnreachableError,
  validateEntities,
} from "./api";
import {
  completeCallbackOnce,
  getSession,
  resetCallbackForTests,
} from "./auth";
import { parseJson } from "./json";

beforeEach(async () => {
  resetCallbackForTests();
  await completeCallbackOnce(
    {
      signinCallback: vi.fn().mockResolvedValue({
        access_token: "admin-token",
        state: {},
        profile: { sub: "admin", exp: Math.floor(Date.now() / 1000) + 3600 },
      }),
    } as unknown as UserManager,
    "",
  );
});

describe("admin API client", () => {
  it("preserves large integers and decimal spellings when raw JSON is supported", () => {
    const raw = parseJson('{"large":9007199254740993,"decimal":1.0}') as Record<
      string,
      unknown
    >;
    expect(JSON.stringify(raw)).toBe(
      '{"large":9007199254740993,"decimal":1.0}',
    );
  });

  it("rejects malformed entity fields and unsupported statuses", () => {
    expect(() =>
      validateEntities([
        {
          name: "bad name",
          version: 1,
          status: "active",
          definition: {},
          hash: "x",
          created_at: "2026-01-01T00:00:00Z",
        },
      ]),
    ).toThrow("Invalid entities response");
    expect(() =>
      validateEntities([
        {
          name: "customers",
          version: 1,
          status: "unknown",
          definition: {},
          hash: "x",
          created_at: "2026-01-01T00:00:00Z",
        },
      ]),
    ).toThrow("Invalid entities response");
  });
  it("rejects paths outside the admin API", async () => {
    const fetcher = vi.fn();
    await expect(apiGet("/users", { fetcher })).rejects.toThrow(
      "API path is not allowed",
    );
    await expect(apiGet("/_admin/v2/entities", { fetcher })).rejects.toThrow(
      "API path is not allowed",
    );
    await expect(apiGet("/_admin/v1/../../x", { fetcher })).rejects.toThrow(
      "API path is not allowed",
    );
    await expect(apiGet("/_admin/v1/%2e%2e/x", { fetcher })).rejects.toThrow(
      "API path is not allowed",
    );
    await expect(
      apiGet("https://other.example/_admin/v1/entities", { fetcher }),
    ).rejects.toThrow("API path is not allowed");
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("allows reads without a session when authentication is disabled", async () => {
    resetCallbackForTests();
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response("[]", { status: 200 }));
    await expect(
      apiGet("/_admin/v1/entities", { fetcher, authDisabled: true }),
    ).resolves.toEqual([]);
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/entities",
      expect.objectContaining({
        headers: { Accept: "application/json" },
        cache: "no-store",
      }),
    );
  });

  it("passes AbortSignal through and disables HTTP caching", async () => {
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response("[]", { status: 200 }));
    const controller = new AbortController();
    await apiGet("/_admin/v1/entities", { fetcher, signal: controller.signal });
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/entities",
      expect.objectContaining({ signal: controller.signal, cache: "no-store" }),
    );
  });

  it("requires the entities response to be an array", async () => {
    const fetcher = vi
      .fn()
      .mockResolvedValue(
        new Response(JSON.stringify({ entities: [] }), { status: 200 }),
      );
    await expect(apiGetEntities({ fetcher })).rejects.toThrow(
      "Invalid entities response",
    );
  });

  it("uses a GET that stays on this origin and surfaces server errors", async () => {
    const fetcher = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ title: "No access" }), {
        status: 403,
        headers: {
          "X-Request-ID": "req-123",
          "Retry-After": "5",
          "Content-Type": "application/json",
        },
      }),
    );
    try {
      await apiGet("/_admin/v1/entities", { fetcher });
      throw new Error("Expected request to fail");
    } catch (error) {
      expect(error).toBeInstanceOf(ApiError);
      expect(error).toMatchObject({
        status: 403,
        title: "No access",
        requestId: "req-123",
        retryAfter: "5",
      });
    }
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/entities",
      expect.objectContaining({
        method: "GET",
        credentials: "same-origin",
        redirect: "error",
      }),
    );
  });

  it("tells an unreachable server from a request that was cancelled", async () => {
    // A redirect to the sign-in of a proxy fails like a missing network.
    const fetcher = vi.fn().mockRejectedValue(new TypeError("Failed to fetch"));
    await expect(
      apiGet("/_admin/v1/entities", { fetcher }),
    ).rejects.toBeInstanceOf(UnreachableError);

    const cancelled = new DOMException("Aborted", "AbortError");
    const controller = new AbortController();
    controller.abort();
    await expect(
      apiGet("/_admin/v1/entities", {
        fetcher: vi.fn().mockRejectedValue(cancelled),
        signal: controller.signal,
      }),
    ).rejects.toBe(cancelled);
  });

  it("clears the session and emits session-expired on 401", async () => {
    const expired = vi.fn();
    window.addEventListener("admin-session-expired", expired);
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response(null, { status: 401 }));
    await expect(
      apiGet("/_admin/v1/entities", { fetcher }),
    ).rejects.toMatchObject({
      status: 401,
    });
    expect(getSession()).toBeNull();
    expect(expired).toHaveBeenCalledOnce();
    window.removeEventListener("admin-session-expired", expired);
  });

  it("ignores a 401 from a request made with an older session", async () => {
    let resolveResponse!: (response: Response) => void;
    const fetcher = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          resolveResponse = resolve;
        }),
    );
    const expired = vi.fn();
    window.addEventListener("admin-session-expired", expired);
    const request = apiGet("/_admin/v1/entities", { fetcher });
    resetCallbackForTests();
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "new-token",
          state: {},
          profile: { sub: "new", exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
      } as unknown as UserManager,
      "",
    );
    resolveResponse(new Response(null, { status: 401 }));
    await expect(request).rejects.toMatchObject({ status: 401 });
    expect(getSession()?.accessToken).toBe("new-token");
    expect(expired).not.toHaveBeenCalled();
    window.removeEventListener("admin-session-expired", expired);
  });

  it("clears the requesting session on a 403 from any endpoint", async () => {
    const denied = vi.fn();
    window.addEventListener("admin-access-denied", denied);
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response(null, { status: 403 }));
    await expect(
      apiGet("/_admin/v1/deliveries?status=failed", { fetcher }),
    ).rejects.toMatchObject({ status: 403 });
    expect(getSession()).toBeNull();
    expect(denied).toHaveBeenCalledOnce();
    window.removeEventListener("admin-access-denied", denied);
  });

  it("keeps the session and the details when a write is refused", async () => {
    const denied = vi.fn();
    window.addEventListener("admin-access-denied", denied);
    for (const status of [403, 409, 412, 422]) {
      const fetcher = vi.fn().mockResolvedValue(
        new Response('{"title":"Refused","count":2,"examples":[]}', {
          status,
        }),
      );
      await expect(
        apiWrite(
          "/_admin/v1/entities/items",
          { method: "PUT", json: '{"max":9007199254740993}', ifMatch: 3 },
          { fetcher },
        ),
      ).rejects.toMatchObject({
        status,
        title: "Refused",
        details: { count: 2, examples: [] },
      });
      expect(fetcher).toHaveBeenCalledExactlyOnceWith(
        "/_admin/v1/entities/items",
        expect.objectContaining({
          method: "PUT",
          body: '{"max":9007199254740993}',
          credentials: "same-origin",
          redirect: "error",
          headers: {
            Accept: "application/json",
            Authorization: "Bearer admin-token",
            "Content-Type": "application/json",
            "If-Match": '"3"',
          },
        }),
      );
    }
    expect(getSession()).not.toBeNull();
    expect(denied).not.toHaveBeenCalled();
    window.removeEventListener("admin-access-denied", denied);
  });

  it("ends the session on a 401 to a write and rejects foreign paths", async () => {
    const write = { method: "POST", json: "{}" } as const;
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response(null, { status: 401 }));
    await expect(
      apiWrite("https://other.example/_admin/v1/entities", write, { fetcher }),
    ).rejects.toThrow("API path is not allowed");
    expect(fetcher).not.toHaveBeenCalled();
    await expect(
      apiWrite("/_admin/v1/entities", write, { fetcher }),
    ).rejects.toMatchObject({ status: 401 });
    expect(getSession()).toBeNull();
  });

  it("rejects a malformed caller", async () => {
    for (const body of ["null", "{}", '{"subject":"a","can_publish":"yes"}'])
      await expect(
        apiGetCaller({
          fetcher: vi.fn().mockResolvedValue(new Response(body)),
        }),
      ).rejects.toThrow("Invalid caller response");
  });

  it("ignores a late 403 from an older session", async () => {
    let resolveResponse!: (response: Response) => void;
    const fetcher = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          resolveResponse = resolve;
        }),
    );
    const denied = vi.fn();
    window.addEventListener("admin-access-denied", denied);
    const request = apiGet("/_admin/v1/entities", { fetcher });
    await Promise.resolve();
    resetCallbackForTests();
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "new-token",
          state: {},
          profile: { sub: "new", exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
      } as never,
      "",
    );
    resolveResponse(new Response(null, { status: 403 }));
    await expect(request).rejects.toMatchObject({ status: 403 });
    expect(getSession()?.accessToken).toBe("new-token");
    expect(denied).not.toHaveBeenCalled();
    window.removeEventListener("admin-access-denied", denied);
  });

  it("does not send an expired session token", async () => {
    resetCallbackForTests();
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "expired-token",
          expires_at: Math.floor(Date.now() / 1000) - 1,
          profile: { exp: Math.floor(Date.now() / 1000) + 60 },
        }),
      } as never,
      "",
    );
    const fetcher = vi.fn();
    await expect(apiGet("/_admin/v1/entities", { fetcher })).rejects.toThrow(
      "Authentication required",
    );
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("keeps a 403 as a normal error when authentication is disabled", async () => {
    resetCallbackForTests();
    const denied = vi.fn();
    window.addEventListener("admin-access-denied", denied);
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response(null, { status: 403 }));
    await expect(
      apiGet("/_admin/v1/entities", { fetcher, authDisabled: true }),
    ).rejects.toMatchObject({ status: 403 });
    expect(denied).not.toHaveBeenCalled();
    window.removeEventListener("admin-access-denied", denied);
  });

  it("allows at most two attempts for 429 and honors Retry-After up to 30 seconds", () => {
    const error = new ApiError(
      new Response(null, { status: 429, headers: { "Retry-After": "80" } }),
      "Slow down",
    );
    expect(queryRetry(0, error)).toBe(true);
    expect(queryRetry(1, error)).toBe(false);
    expect(queryRetryDelay(0, error)).toBe(30_000);
  });

  it("does not retry other 4xx and allows one retry for network and 5xx errors", () => {
    const forbidden = new ApiError(
      new Response(null, { status: 403 }),
      "Forbidden",
    );
    const unavailable = new ApiError(
      new Response(null, { status: 503 }),
      "Unavailable",
    );
    expect(queryRetry(0, forbidden)).toBe(false);
    expect(queryRetry(0, unavailable)).toBe(true);
    expect(queryRetry(1, unavailable)).toBe(false);
    expect(queryRetry(0, new TypeError("network"))).toBe(true);
    expect(queryRetry(1, new TypeError("network"))).toBe(false);
  });
});
