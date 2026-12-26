import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import type { UserManager } from "oidc-client-ts";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  completeCallbackOnce,
  getSession,
  resetCallbackForTests,
} from "./auth";
import { hasDrafts, writeDraft } from "./drafts";
import { createAppRouter } from "./router";

const fetcher = vi.fn();

beforeEach(() => {
  cleanup();
  Object.defineProperty(window, "isSecureContext", {
    configurable: true,
    value: true,
  });
  resetCallbackForTests();
  fetcher.mockReset();
  vi.stubGlobal("fetch", fetcher);
});

describe("invalid records page", () => {
  const record = (id: string, extra: Record<string, unknown> = {}) => ({
    id,
    revision: 1,
    schema_version: 2,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-02T00:00:00Z",
    data: {},
    ...extra,
  });
  const entityList = () =>
    new Response(
      JSON.stringify([
        {
          name: "customers",
          version: 1,
          status: "active",
          definition: {},
          hash: "h",
          created_at: "2026-01-01T00:00:00Z",
        },
        {
          name: "orders",
          version: 1,
          status: "active",
          definition: {},
          hash: "h",
          created_at: "2026-01-01T00:00:00Z",
        },
      ]),
    );

  it("keeps the selection in the URL and sends no invalid-record request before selection", async () => {
    fetcher.mockImplementation((path: string) =>
      path === "/_admin/v1/entities"
        ? Promise.resolve(entityList())
        : Promise.resolve(
            new Response(JSON.stringify({ items: [], next_cursor: "" })),
          ),
    );
    renderAt("/invalid-records", true);
    expect(
      await screen.findByRole("combobox", { name: "Entity" }),
    ).toBeTruthy();
    expect(
      screen.getByRole("heading", { name: "Choose an entity" }),
    ).toBeTruthy();
    expect(
      fetcher.mock.calls.some(([path]) => String(path).includes("/invalid?")),
    ).toBe(false);
    fireEvent.change(screen.getByRole("combobox", { name: "Entity" }), {
      target: { value: "customers" },
    });
    expect(
      await screen.findByRole("heading", { name: "No invalid records" }),
    ).toBeTruthy();
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/entities/customers/invalid?limit=50",
      expect.anything(),
    );
    expect(screen.getByRole("link", { name: "Entity details" })).toBeTruthy();
  });

  it("paginates with an encoded cursor and removes repeated IDs", async () => {
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities") return Promise.resolve(entityList());
      if (path === "/_admin/v1/entities/customers/invalid?limit=50")
        return Promise.resolve(
          new Response(
            JSON.stringify({
              items: [
                record("one", { warnings: [{ path: "", message: "bad" }] }),
              ],
              next_cursor: "a+/=",
            }),
          ),
        );
      return Promise.resolve(
        new Response(
          JSON.stringify({
            items: [record("one"), record("two")],
            next_cursor: "",
          }),
        ),
      );
    });
    renderAt("/invalid-records?entity=customers", true);
    expect(await screen.findByText("record: bad")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByText("All 2 loaded")).toBeTruthy();
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/entities/customers/invalid?limit=50&cursor=a%2B%2F%3D",
      expect.anything(),
    );
    expect(screen.getAllByRole("heading", { name: "one" })).toHaveLength(1);
  });

  it("keeps first page records after a later failure and retries only that page", async () => {
    let allowLaterPage = false;
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities") return Promise.resolve(entityList());
      if (path === "/_admin/v1/entities/customers/invalid?limit=50")
        return Promise.resolve(
          new Response(
            JSON.stringify({ items: [record("kept")], next_cursor: "next" }),
          ),
        );
      return Promise.resolve(
        !allowLaterPage
          ? new Response(null, { status: 400 })
          : new Response(
              JSON.stringify({ items: [record("later")], next_cursor: "" }),
            ),
      );
    });
    renderAt("/invalid-records?entity=customers", true);
    expect(await screen.findByRole("heading", { name: "kept" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "kept" })).toBeTruthy();
    allowLaterPage = true;
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByRole("heading", { name: "later" })).toBeTruthy();
    expect(screen.getByText("All 2 loaded")).toBeTruthy();
  });

  it("shows missing reasons, exact large numbers, and HTML as text", async () => {
    fetcher.mockImplementation((path: string) =>
      path === "/_admin/v1/entities"
        ? Promise.resolve(entityList())
        : Promise.resolve(
            new Response(
              '{"items":[{"id":"large-id","revision":1,"schema_version":1,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-02T00:00:00Z","data":{"amount":9007199254740993,"html":"<img src=x onerror=alert(1)>"}}],"next_cursor":""}',
            ),
          ),
    );
    renderAt("/invalid-records?entity=customers", true);
    expect(
      await screen.findByText(
        "No reason reported. A referenced record may be missing.",
      ),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show record data" }));
    expect(screen.getByText("9007199254740993")).toBeTruthy();
    expect(
      await screen.findByText(/<img src=x onerror=alert\(1\)>/),
    ).toBeTruthy();
    expect(document.querySelector("img[src='x']")).toBeNull();
  });

  it("shows that an entity has no invalid records", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityList()
          : new Response('{"items":[],"next_cursor":""}'),
      ),
    );
    renderAt("/invalid-records?entity=customers", true);
    expect(
      await screen.findByRole("heading", { name: "No invalid records" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Load more" })).toBeNull();
  });

  it("handles invalid names and 404", async () => {
    fetcher.mockImplementation((path: string) =>
      path === "/_admin/v1/entities"
        ? Promise.resolve(entityList())
        : Promise.resolve(new Response(null, { status: 404 })),
    );
    renderAt("/invalid-records?entity=customers", true);
    expect(
      await screen.findByRole("heading", { name: "Entity not found" }),
    ).toBeTruthy();
    cleanup();
    fetcher.mockClear();
    renderAt("/invalid-records?entity=Bad-Name", true);
    expect(
      await screen.findByRole("heading", { name: "Entity not found" }),
    ).toBeTruthy();
    expect(
      fetcher.mock.calls.some(([path]) => String(path).includes("/invalid?")),
    ).toBe(false);
  });

  it("does not show records from the previous entity after switching", async () => {
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities") return Promise.resolve(entityList());
      const id = String(path).includes("/orders/")
        ? "order-record"
        : "customer-record";
      return Promise.resolve(
        new Response(JSON.stringify({ items: [record(id)], next_cursor: "" })),
      );
    });
    renderAt("/invalid-records?entity=customers", true);
    expect(
      await screen.findByRole("heading", { name: "customer-record" }),
    ).toBeTruthy();
    fireEvent.change(screen.getByRole("combobox", { name: "Entity" }), {
      target: { value: "orders" },
    });
    expect(
      await screen.findByRole("heading", { name: "order-record" }),
    ).toBeTruthy();
    expect(
      screen.queryByRole("heading", { name: "customer-record" }),
    ).toBeNull();
  });
});

describe("deliveries page", () => {
  const delivery = (id: string, status: "failed" | "pending", extra = {}) => ({
    id,
    entity: "customers",
    webhook: "Billing endpoint",
    event: "record.updated",
    record_id: "record-1",
    revision: 3,
    occurred_at: "2026-01-02T03:04:05Z",
    attempts: 0,
    next_attempt: "2026-01-02T04:04:05Z",
    status,
    last_error: "",
    ...extra,
  });
  const entityResponse = () => new Response("[]");

  it("loads the failed list by default and switches lists through URL buttons", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(
              JSON.stringify(
                path.includes("status=pending")
                  ? [delivery("pending-id", "pending")]
                  : [delivery("failed-id", "failed")],
              ),
            ),
      ),
    );
    renderAt("/deliveries", true);
    await screen.findByRole("button", { name: "Refresh" });
    expect(await screen.findByText("failed-id")).toBeTruthy();
    expect(fetcher).toHaveBeenCalledWith(
      "/_admin/v1/deliveries?status=failed&limit=200",
      expect.anything(),
    );
    expect(
      screen
        .getByRole("button", { name: "Failed" })
        .getAttribute("aria-pressed"),
    ).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: "Pending" }));
    expect(await screen.findByText("pending-id")).toBeTruthy();
    expect(screen.queryByText("failed-id")).toBeNull();
    expect(
      screen
        .getByRole("button", { name: "Pending" })
        .getAttribute("aria-pressed"),
    ).toBe("true");
  });

  it("loads a list again when it is reopened, but not on window focus", async () => {
    const requests: string[] = [];
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities")
        return Promise.resolve(entityResponse());
      requests.push(path);
      const status = path.includes("status=pending") ? "pending" : "failed";
      return Promise.resolve(
        new Response(
          JSON.stringify([delivery(`${status}-${requests.length}`, status)]),
        ),
      );
    });
    renderAt("/deliveries", true);
    expect(await screen.findByText("failed-1")).toBeTruthy();
    fireEvent(document, new Event("visibilitychange"));
    fireEvent.click(screen.getByRole("button", { name: "Pending" }));
    expect(await screen.findByText("pending-2")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Failed" }));
    expect(await screen.findByText("failed-3")).toBeTruthy();
    expect(screen.queryByText("failed-1")).toBeNull();
  });

  it("honors the pending URL and shows next attempt only for pending deliveries", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(
              JSON.stringify([
                delivery(
                  "selected",
                  path.includes("pending") ? "pending" : "failed",
                ),
              ]),
            ),
      ),
    );
    renderAt("/deliveries?status=pending", true);
    expect(await screen.findByText("selected")).toBeTruthy();
    expect(screen.getByText("Next attempt")).toBeTruthy();
    cleanup();
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(JSON.stringify([delivery("failed-one", "failed")])),
      ),
    );
    renderAt("/deliveries?status=unknown", true);
    expect(await screen.findByText("failed-one")).toBeTruthy();
    expect(screen.queryByText("Next attempt")).toBeNull();
  });

  it("refresh repeats the selected request and keeps prior deliveries after a failed refresh", async () => {
    let calls = 0;
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities")
        return Promise.resolve(entityResponse());
      calls += 1;
      return Promise.resolve(
        calls === 1
          ? new Response(JSON.stringify([delivery("still-here", "failed")]))
          : new Response(null, { status: 400 }),
      );
    });
    renderAt("/deliveries", true);
    expect(await screen.findByText("still-here")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(screen.getByText("still-here")).toBeTruthy();
    expect(calls).toBe(2);
    expect(
      fetcher.mock.calls.every(
        ([path]) =>
          path === "/_admin/v1/entities" ||
          path === "/_admin/v1/deliveries?status=failed&limit=200",
      ),
    ).toBe(true);
  });

  it("shows the empty state and renders an HTML last error as text", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities" ? entityResponse() : new Response("[]"),
      ),
    );
    renderAt("/deliveries", true);
    expect(
      await screen.findByRole("heading", { name: "No failed deliveries" }),
    ).toBeTruthy();
    cleanup();
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(
              JSON.stringify([
                delivery("html-id", "failed", {
                  last_error: "<img src=x onerror=alert(1)>",
                }),
              ]),
            ),
      ),
    );
    renderAt("/deliveries", true);
    expect(
      await screen.findByText("<img src=x onerror=alert(1)>"),
    ).toBeTruthy();
    expect(document.querySelector("img[src='x']")).toBeNull();
  });

  it("shows the 200 item notice only when the response reaches the limit", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(
              JSON.stringify(
                Array.from({ length: 200 }, (_, i) =>
                  delivery(`item-${i}`, "failed"),
                ),
              ),
            ),
      ),
    );
    renderAt("/deliveries", true);
    expect(
      await screen.findByText(
        "Showing the first 200 deliveries. There may be more.",
      ),
    ).toBeTruthy();
    cleanup();
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(
              JSON.stringify(
                Array.from({ length: 199 }, (_, i) =>
                  delivery(`item-${i}`, "failed"),
                ),
              ),
            ),
      ),
    );
    renderAt("/deliveries", true);
    expect(await screen.findByText("199 deliveries")).toBeTruthy();
    expect(
      screen.queryByText(
        "Showing the first 200 deliveries. There may be more.",
      ),
    ).toBeNull();
  });

  it("rejects a response containing a delivery with the other status", async () => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        path === "/_admin/v1/entities"
          ? entityResponse()
          : new Response(JSON.stringify([delivery("wrong", "pending")])),
      ),
    );
    renderAt("/deliveries", true);
    expect(
      await screen.findByRole("alert", {}, { timeout: 3000 }),
    ).toBeTruthy();
    expect(screen.getByText(/Could not load failed deliveries/)).toBeTruthy();
  });
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

async function seedSession() {
  await completeCallbackOnce(
    {
      signinCallback: vi.fn().mockResolvedValue({
        access_token: "admin-token",
        state: {},
        profile: {
          name: "Admin User",
          exp: Math.floor(Date.now() / 1000) + 3600,
        },
      }),
      removeUser: vi.fn().mockResolvedValue(undefined),
    } as never,
    "",
  );
}

function renderAt(
  path: string,
  authDisabled = false,
  manager: UserManager | null = null,
  configOverrides: Record<string, unknown> = {},
) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const router = createAppRouter(
    {
      config: { auth_disabled: authDisabled, ...configOverrides } as never,
      manager,
      queryClient,
    },
    createMemoryHistory({ initialEntries: [path] }),
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return queryClient;
}

describe("application router", () => {
  const entityV1 = {
    name: "customers",
    version: 1,
    status: "active",
    definition: { label: "<img src=x onerror=alert(1)>" },
    hash: "hash-1",
    created_at: "2026-01-01T00:00:00Z",
  };
  const entityDetail = {
    ...entityV1,
    version: 2,
    hash: "hash-2",
    created_at: "2026-02-01T00:00:00Z",
    versions: [
      entityV1,
      {
        ...entityV1,
        version: 2,
        hash: "hash-2",
        created_at: "2026-02-01T00:00:00Z",
      },
    ],
  };
  const routeEntities = (detailStatus = 200) =>
    fetcher.mockImplementation((path: string) => {
      if (path === "/_admin/v1/entities/customers")
        return Promise.resolve(
          new Response(JSON.stringify(entityDetail), { status: detailStatus }),
        );
      return Promise.resolve(
        new Response(JSON.stringify([entityV1]), { status: 200 }),
      );
    });

  it("filters entities by name and announces the result count", async () => {
    fetcher.mockResolvedValue(
      new Response(JSON.stringify([entityV1, { ...entityV1, name: "orders" }])),
    );
    renderAt("/entities", true);
    expect(await screen.findByRole("link", { name: "customers" })).toBeTruthy();
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Filter entities by name" }),
      { target: { value: "order" } },
    );
    expect(await screen.findByRole("link", { name: "orders" })).toBeTruthy();
    expect(screen.queryByRole("link", { name: "customers" })).toBeNull();
    expect(
      screen
        .getAllByRole("status")
        .some((node) => node.textContent === "1 result"),
    ).toBe(true);
  });

  it.each([
    {
      writes: true,
      caller: '{"subject":"a","can_publish":true}',
      shown: true,
      editor: "Definition",
    },
    {
      writes: true,
      caller: '{"subject":"a","can_publish":false}',
      shown: false,
    },
    {
      writes: true,
      caller: "{}",
      shown: false,
      editor: "Could not check your permissions.",
    },
    {
      writes: false,
      caller: '{"subject":"a","can_publish":true}',
      shown: false,
    },
  ])("shows editing commands only when allowed: %o", async (item) => {
    fetcher.mockImplementation((path: string) =>
      Promise.resolve(
        new Response(
          path === "/_admin/v1/me"
            ? item.caller
            : JSON.stringify(
                path === "/_admin/v1/entities/customers"
                  ? entityDetail
                  : [entityV1],
              ),
        ),
      ),
    );
    const wasAsked = () =>
      fetcher.mock.calls.some(([path]) => path === "/_admin/v1/me");
    for (const { path, ready, command, href } of [
      {
        path: "/entities",
        ready: "customers",
        command: "New entity",
        href: "/new-entity",
      },
      {
        path: "/entities/customers",
        ready: "← All entities",
        command: "Edit",
        href: "/entities/customers/edit",
      },
    ]) {
      renderAt(path, true, null, { writes: item.writes });
      await screen.findByRole("link", { name: ready });
      if (item.shown)
        expect(
          (await screen.findByRole("link", { name: command })).getAttribute(
            "href",
          ),
        ).toBe(href);
      else {
        await act(async () => {
          await new Promise((resolve) => setTimeout(resolve, 20));
        });
        expect(screen.queryByRole("link", { name: command })).toBeNull();
      }
      cleanup();
    }
    for (const path of ["/new-entity", "/entities/customers/edit"]) {
      renderAt(path, true, null, { writes: item.writes });
      expect(
        await screen.findByRole(
          item.shown ? "textbox" : "heading",
          { name: item.editor ?? "Editing is not available" },
          // A failed check is repeated once after a second.
          { timeout: 3000 },
        ),
      ).toBeTruthy();
      expect(
        screen.getByRole("heading", {
          name: path === "/new-entity" ? "New entity" : "Edit customers",
        }),
      ).toBeTruthy();
      cleanup();
    }
    expect(wasAsked()).toBe(item.writes);
  });

  it("distinguishes an empty collection from a filter with no matches", async () => {
    fetcher.mockResolvedValue(new Response("[]"));
    renderAt("/entities", true);
    expect(
      await screen.findByRole("heading", { name: "No entities" }),
    ).toBeTruthy();
    cleanup();
    fetcher.mockResolvedValue(new Response(JSON.stringify([entityV1])));
    renderAt("/entities", true);
    fireEvent.change(
      await screen.findByRole("searchbox", { name: "Filter entities by name" }),
      { target: { value: "missing" } },
    );
    expect(
      await screen.findByRole("heading", { name: "No results" }),
    ).toBeTruthy();
  });

  it("shows the requested definition version and updates it through the URL state", async () => {
    routeEntities();
    renderAt("/entities/customers?version=1", true);
    expect(
      await screen.findByRole("heading", { name: "customers" }),
    ).toBeTruthy();
    expect(await screen.findByText(/Definition · version 1/)).toBeTruthy();
    expect(
      screen.getByLabelText("Definition for version 1").textContent,
    ).toContain("<img src=x");
    fireEvent.click(screen.getByRole("button", { name: /Version 2/ }));
    expect(await screen.findByText(/Definition · version 2/)).toBeTruthy();
  });

  it("falls back to the current definition for an invalid version", async () => {
    routeEntities();
    renderAt("/entities/customers?version=999", true);
    expect(await screen.findByText(/Definition · version 2/)).toBeTruthy();
  });

  it("renders a missing entity as Entity not found without Retry", async () => {
    routeEntities(404);
    renderAt("/entities/customers", true);
    expect(
      await screen.findByRole("heading", { name: "Entity not found" }),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });

  it("announces successful and failed clipboard copies", async () => {
    fetcher.mockResolvedValue(new Response("[]"));
    renderAt("/entities", true);
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText },
    });
    // The copy control is exercised on the entity detail below.
    cleanup();
    routeEntities();
    renderAt("/entities/customers", true);
    fireEvent.click(await screen.findByRole("button", { name: "Copy hash" }));
    expect(await screen.findByText("Copied")).toBeTruthy();
    writeText.mockRejectedValueOnce(new Error("denied"));
    fireEvent.click(screen.getByRole("button", { name: "Copy definition" }));
    expect(await screen.findByText("Copy failed")).toBeTruthy();
  });

  it("shows authentication disabled and the entity count", async () => {
    fetcher.mockResolvedValue(
      new Response(JSON.stringify([entityV1, { ...entityV1, name: "orders" }])),
    );
    renderAt("/", true);
    expect(await screen.findByText("2", { selector: "p" })).toBeTruthy();
    expect(screen.getByText("Authentication is disabled")).toBeTruthy();
  });

  it("shows access denied on 403", async () => {
    await seedSession();
    fetcher.mockResolvedValue(new Response(null, { status: 403 }));
    renderAt("/");
    expect(
      await screen.findByRole("heading", { name: "Access denied" }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeTruthy();
    expect(localStorage.getItem("entitybase-signed-out")).toMatch(/^\d+$/);
  });

  it("shows Session expired after a 401", async () => {
    await seedSession();
    fetcher.mockResolvedValue(new Response(null, { status: 401 }));
    renderAt("/");
    expect(
      await screen.findByRole("heading", { name: "Session expired" }),
    ).toBeTruthy();
  });

  it("expires the session when its deadline is reached", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(new Date("2026-01-01T00:00:00Z"));
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "admin-token",
          expires_at: Math.floor(Date.now() / 1000) + 10,
          state: {},
          profile: {
            name: "Admin User",
            exp: Math.floor(Date.now() / 1000) + 3600,
          },
        }),
      } as never,
      "",
    );
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/");
    await vi.advanceTimersByTimeAsync(10_000);
    expect(
      await screen.findByRole("heading", { name: "Session expired" }),
    ).toBeTruthy();
    vi.useRealTimers();
  });

  it("checks expiration when the tab becomes visible after timers were delayed", async () => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-01-01T00:00:00Z"));
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "admin-token",
          expires_at: Math.floor(Date.now() / 1000) + 10,
          state: {},
          profile: {
            name: "Admin User",
            exp: Math.floor(Date.now() / 1000) + 3600,
          },
        }),
      } as never,
      "",
    );
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/");
    await act(async () => Promise.resolve());
    vi.setSystemTime(new Date("2026-01-01T00:00:11Z"));
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      value: "visible",
    });
    expect(document.visibilityState).toBe("visible");
    await act(async () => {
      fireEvent(document, new Event("visibilitychange"));
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(
      screen.getByRole("heading", { name: "Session expired" }),
    ).toBeTruthy();
  });

  it("hides console data after sign out", async () => {
    await seedSession();
    fetcher.mockResolvedValue(new Response(JSON.stringify([entityV1])));
    renderAt("/");
    expect(await screen.findByText("1", { selector: "p" })).toBeTruthy();
    writeDraft("admin", "customers", {
      text: "{}",
      base: 1,
      savedAt: "2026-01-01T00:00:00Z",
    });
    const confirm = vi.fn().mockReturnValueOnce(false).mockReturnValue(true);
    vi.stubGlobal("confirm", confirm);
    fireEvent.click(screen.getByRole("button", { name: /Sign out/ }));
    expect(getSession()).not.toBeNull();
    expect(hasDrafts()).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: /Sign out/ }));
    expect(hasDrafts()).toBe(false);
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeTruthy();
    expect(screen.queryByText("1", { selector: "p" })).toBeNull();
  });

  it("signs out when another tab sets the signed out marker", async () => {
    await seedSession();
    fetcher.mockResolvedValue(new Response(JSON.stringify([entityV1])));
    renderAt("/");
    expect(await screen.findByText("1", { selector: "p" })).toBeTruthy();
    writeDraft("admin", "customers", {
      text: "{}",
      base: 1,
      savedAt: "2026-01-01T00:00:00Z",
    });
    fireEvent(
      window,
      new StorageEvent("storage", {
        key: "entitybase-signed-out",
        newValue: "123",
      }),
    );
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeTruthy();
    expect(screen.queryByText("1", { selector: "p" })).toBeNull();
    expect(screen.queryByText("Session expired")).toBeNull();
    expect(getSession()).toBeNull();
    expect(hasDrafts()).toBe(false);
    expect(localStorage.getItem("entitybase-signed-out")).toBeNull();
  });

  it("does not render a protected route without a session", async () => {
    renderAt("/unknown");
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeTruthy();
    expect(
      screen.queryByRole("complementary", { name: "Main navigation" }),
    ).toBeNull();
    expect(
      screen.queryByRole("heading", { name: "Page not found" }),
    ).toBeNull();
  });

  it("marks the active navigation item", async () => {
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/entities", true);
    const active = await screen.findByRole("link", { name: "Entities" });
    expect(active.getAttribute("aria-current")).toBe("page");
    expect(screen.getByRole("heading", { name: "Entities" })).toBeTruthy();
  });

  it("moves focus with the skip button without leaving the page", async () => {
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/entities", true);
    expect(
      await screen.findByRole("complementary", { name: "Main navigation" }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Skip to content" }));
    expect(document.activeElement?.id).toBe("main-content");
    expect(screen.getByRole("heading", { name: "Entities" })).toBeTruthy();
  });

  it.each(["/entities/%25", "/entities/Not-Valid"])(
    "keeps the console usable for the invalid name in %s",
    async (path) => {
      fetcher.mockResolvedValue(new Response(JSON.stringify([])));
      renderAt(path, true);
      expect(
        await screen.findByRole("heading", { name: "Entity not found" }),
      ).toBeTruthy();
      expect(screen.getByRole("link", { name: "Entities" })).toBeTruthy();
    },
  );

  it("shows the not found page inside the console", async () => {
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/no-such-page", true);
    expect(
      await screen.findByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
  });

  it("closes the mobile drawer after selecting a navigation item", async () => {
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    const listeners = new Set<(event: MediaQueryListEvent) => void>();
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === "(max-width: 767px)",
      media: query,
      addEventListener: (
        _: string,
        callback: (event: MediaQueryListEvent) => void,
      ) => listeners.add(callback),
      removeEventListener: (
        _: string,
        callback: (event: MediaQueryListEvent) => void,
      ) => listeners.delete(callback),
      addListener: () => undefined,
      removeListener: () => undefined,
      onchange: null,
      dispatchEvent: () => true,
    }));
    renderAt("/", true);
    fireEvent.click(
      await screen.findByRole("button", { name: "Toggle navigation menu" }),
    );
    const drawer = await screen.findByRole("dialog", {
      name: "Main navigation",
    });
    expect(drawer.getAttribute("data-state")).toBe("expanded");
    fireEvent.click(screen.getByRole("link", { name: "Entities" }));
    expect(drawer.getAttribute("data-state")).toBe("collapsed");
  });

  it("keeps the login error route reachable without a session", async () => {
    renderAt("/login-error");
    expect(
      await screen.findByRole("heading", { name: "Sign in failed" }),
    ).toBeTruthy();
  });

  it("returns a signed in user from login error to home", async () => {
    await seedSession();
    fetcher.mockResolvedValue(new Response(JSON.stringify([])));
    renderAt("/login-error");
    expect(await screen.findByText("0", { selector: "p" })).toBeTruthy();
    expect(
      screen.queryByRole("heading", { name: "Sign in failed" }),
    ).toBeNull();
  });

  it("shows a message when starting sign in fails", async () => {
    const manager = {
      signinRedirect: vi.fn().mockRejectedValue(new Error("failed")),
    } as unknown as UserManager;
    renderAt("/", false, manager);
    fireEvent.click(await screen.findByRole("button", { name: "Sign in" }));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Could not start sign in",
    );
  });

  it("shows read failure details and retries", async () => {
    await seedSession();
    fetcher
      .mockResolvedValueOnce(
        new Response(null, {
          status: 404,
          headers: { "X-Request-ID": "req-503" },
        }),
      )
      .mockResolvedValueOnce(new Response(JSON.stringify([])));
    renderAt("/");
    expect(await screen.findByText("Request ID: req-503")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("0", { selector: "p" })).toBeTruthy();
  });
});
