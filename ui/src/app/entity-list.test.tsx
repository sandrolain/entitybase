import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { parseJson } from "../json";
import { validateMetadata } from "./data-api";
import {
  columnsFor,
  displayValue,
  filterableFields,
  filterObject,
  parseListFilter,
  sortableFields,
  startFilter,
} from "./entity-list";
import { sanitizeEntitySearch } from "./entity-list-page";
import { createAppRouter } from "./router";

const metadata = {
  name: "tasks",
  version: 1,
  label: "Tasks",
  schema: {
    type: "object",
    properties: {
      title: { type: "string" },
      status: { type: "string" },
      done: { type: "boolean" },
      score: { type: "integer" },
      tags: { type: "array", items: { type: "string" } },
    },
  },
  display: { label: null, title: "title", columns: [], order: [] },
  relations: [],
  files: [],
  secrets: [],
  search: ["title"],
  indexes: [
    { fields: ["status", "done"], array: false, fold: false },
    { fields: ["score"], array: false, fold: false },
    { fields: ["title"], array: false, fold: true },
    { fields: ["tags"], array: true, fold: false },
  ],
  unindexed: false,
  trash: true,
  operations: ["read", "create", "restore"],
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("entity list helpers", () => {
  it("chooses configured or fallback columns and always adds Updated", () => {
    expect(columnsFor(metadata)).toEqual([
      "title",
      "status",
      "done",
      "score",
      "updated_at",
    ]);
    expect(
      columnsFor({
        ...metadata,
        display: { ...metadata.display, columns: ["score"] },
      }),
    ).toEqual(["score", "updated_at"]);
  });

  it("shows readable values and preserves raw numeric filter values", () => {
    expect([
      displayValue(false),
      displayValue([]),
      displayValue({}),
      displayValue(undefined),
    ]).toEqual(["No", "Empty list", "Empty object", "—"]);
    const raw = parseJson(
      '[{"field":"score","op":"eq","value":9007199254740993}]',
    );
    const filters = parseListFilter(raw, metadata);
    expect(JSON.stringify(filterObject(filters))).toContain("9007199254740993");
    expect(
      parseListFilter(
        [
          { field: "tags", op: "eq", value: "x" },
          { field: "score", op: "contains", value: "x" },
        ],
        metadata,
      ),
    ).toEqual([]);
  });

  it("offers only what the server accepts", () => {
    const operators = Object.fromEntries(
      filterableFields(metadata).map((field) => [field.name, field.operators]),
    );
    // "done" is only the second field of an index.
    expect(Object.keys(operators)).toEqual([
      "title",
      "status",
      "score",
      "tags",
    ]);
    expect(operators.title).toEqual(["ieq", "iprefix"]);
    expect(operators.status).not.toContain("contains");
    expect(operators.tags).toEqual(["contains"]);
    expect(sortableFields(metadata)).toEqual([
      "status",
      "score",
      "created_at",
      "updated_at",
    ]);
    const all = filterableFields({ ...metadata, unindexed: true });
    expect(all.map((field) => field.name)).toContain("done");
  });

  it("starts every filter with a condition that stays in the address", () => {
    for (const field of filterableFields({ ...metadata, unindexed: true }))
      for (const op of field.operators) {
        const filter = startFilter(field, op);
        expect(
          parseListFilter([filter], { ...metadata, unindexed: true }),
        ).toEqual([filter]);
      }
    expect(
      filterObject([{ field: "status", op: "eq", value: "" }]),
    ).toBeUndefined();
  });

  it("keeps only bounded list state in the route and drops malformed values", () => {
    expect(
      sanitizeEntitySearch({
        search: "open",
        filter: "not-json",
        sort: "-score",
        token: "private",
      }),
    ).toEqual({ search: "open", filter: "not-json", sort: "-score" });
    expect(
      sanitizeEntitySearch({
        search: "x".repeat(501),
        sort: 4,
        extra: "private",
      }),
    ).toEqual({});
  });
});

describe("entity list page", () => {
  it("selects loaded rows by title and shows a mixed header checkbox", async () => {
    const permitted = { ...metadata, operations: ["read", "update", "delete"] };
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: "Tasks", operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata"))
        return new Response(JSON.stringify(permitted));
      const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
      return new Response(
        JSON.stringify({
          ...(request.search
            ? { items: [], next_cursor: "", total: 0 }
            : {
                items: [
                  {
                    id: "1",
                    revision: 1,
                    schema_version: 1,
                    created_at: "",
                    updated_at: "",
                    data: { title: "First" },
                  },
                  {
                    id: "2",
                    revision: 2,
                    schema_version: 1,
                    created_at: "",
                    updated_at: "",
                    data: { title: "Second" },
                  },
                ],
                next_cursor: "",
                total: 2,
              }),
        }),
      );
    });
    vi.stubGlobal("fetch", fetcher);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const router = createAppRouter(
      {
        config: { auth_disabled: true } as never,
        manager: null,
        queryClient: client,
      },
      createMemoryHistory({ initialEntries: ["/e/tasks"] }),
    );
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    const first = await screen.findByRole("checkbox", { name: "Select First" });
    expect(
      screen.getByRole("checkbox", { name: "Select all loaded records" }),
    ).toBeTruthy();
    fireEvent.click(first);
    const all = screen.getByRole("checkbox", {
      name: "Select all loaded records",
    }) as HTMLInputElement;
    expect(all.indeterminate).toBe(true);
    expect(screen.getByText("1 selected")).toBeTruthy();
    fireEvent.click(all);
    expect(screen.getByText("2 selected")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Clear" }));
    expect(screen.queryByText("2 selected")).toBeNull();
    fireEvent.click(
      screen.getByRole("checkbox", { name: "Select all loaded records" }),
    );
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search records" }),
      { target: { value: "gone" } },
    );
    expect(
      await screen.findByRole("heading", { name: "No matching records" }),
    ).toBeTruthy();
    expect(screen.queryByText("2 selected")).toBeNull();
    client.clear();
  });

  it("loads readable records, sends count and expand, and shows authorized commands", async () => {
    expect(() => validateMetadata(metadata)).not.toThrow();
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: "Tasks", operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata"))
        return new Response(JSON.stringify(metadata));
      const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
      expect(request.count).toBe(request.cursor ? undefined : true);
      expect(request.filter).toEqual({
        field: "status",
        op: "eq",
        value: "open",
      });
      return new Response(
        JSON.stringify({
          items: [
            request.cursor
              ? {
                  id: "2",
                  revision: 1,
                  schema_version: 1,
                  created_at: "2026-01-03T00:00:00Z",
                  updated_at: "2026-01-04T00:00:00Z",
                  data: { title: "Second page" },
                }
              : {
                  id: "1",
                  revision: 1,
                  schema_version: 1,
                  created_at: "2026-01-01T00:00:00Z",
                  updated_at: "2026-01-02T00:00:00Z",
                  data: { title: "Write tests", status: "open", done: false },
                },
          ],
          next_cursor: request.cursor ? "" : "next",
          total: 1,
        }),
      );
    });
    vi.stubGlobal("fetch", fetcher);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const router = createAppRouter(
      {
        config: { auth_disabled: true } as never,
        manager: null,
        queryClient: client,
      },
      createMemoryHistory({
        initialEntries: [
          `/e/tasks?filter=${encodeURIComponent(`list:${JSON.stringify([{ field: "status", op: "eq", value: "open" }])}`)}&sort=bad&secret=gone`,
        ],
      }),
    );
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    expect(
      await screen.findByRole("link", { name: "Write tests" }),
    ).toBeTruthy();
    expect(screen.getByText("1 record")).toBeTruthy();
    expect(screen.getByRole("link", { name: "New" }).getAttribute("href")).toBe(
      "#/e/tasks/new",
    );
    expect(
      screen.getByRole("link", { name: "Trash" }).getAttribute("href"),
    ).toBe("#/e/tasks/trash");
    expect(
      await screen.findByRole("button", { name: "Load more" }),
    ).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Load more" }));
    expect(
      await screen.findByRole("link", { name: "Second page" }),
    ).toBeTruthy();
    expect(sanitizeEntitySearch({ search: "", extra: "private" })).toEqual({
      search: "",
    });
    client.clear();
    vi.unstubAllGlobals();
  });

  it("shows an explicit read denial and hides controls without permission", async () => {
    const fetcher = vi.fn((path: string) =>
      Promise.resolve(
        new Response(
          JSON.stringify(
            path.endsWith("/metadata")
              ? { ...metadata, operations: ["create"], trash: false }
              : { items: [], next_cursor: "" },
          ),
        ),
      ),
    );
    vi.stubGlobal("fetch", fetcher);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const router = createAppRouter(
      {
        config: { auth_disabled: true } as never,
        manager: null,
        queryClient: client,
      },
      createMemoryHistory({ initialEntries: ["/e/tasks"] }),
    );
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    expect(
      await screen.findByText(
        "Your account cannot read records in this entity.",
      ),
    ).toBeTruthy();
    expect(screen.queryByRole("link", { name: "New" })).toBeNull();
    client.clear();
    vi.unstubAllGlobals();
  });

  it("keeps configured search in the route and shows empty and error states", async () => {
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: null, operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata"))
        return new Response(JSON.stringify(metadata));
      const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
      if (request.search === "fail")
        return new Response(
          JSON.stringify({ title: "Search is unavailable" }),
          { status: 503 },
        );
      return new Response(
        JSON.stringify({ items: [], next_cursor: "", total: 0 }),
      );
    });
    vi.stubGlobal("fetch", fetcher);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const router = createAppRouter(
      {
        config: { auth_disabled: true } as never,
        manager: null,
        queryClient: client,
      },
      createMemoryHistory({ initialEntries: ["/e/tasks?search=missing"] }),
    );
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    const searchBox = await screen.findByRole("searchbox", {
      name: "Search records",
    });
    expect((searchBox as HTMLInputElement).value).toBe("missing");
    expect(
      await screen.findByRole("heading", { name: "No matching records" }),
    ).toBeTruthy();
    fireEvent.change(searchBox, { target: { value: "fail" } });
    expect(await screen.findByRole("alert")).toBeTruthy();
    expect(router.state.location.search.search).toBe("fail");
    expect(
      fetcher.mock.calls.some(([, init]) =>
        String(init?.body).includes('"search":"fail"'),
      ),
    ).toBe(true);
    client.clear();
    vi.unstubAllGlobals();
  });

  it("expands accessible relation cells and uses the related entity title", async () => {
    const withRelation = {
      ...metadata,
      schema: {
        type: "object",
        properties: {
          ...metadata.schema.properties,
          owner: { type: "string" },
        },
      },
      display: { ...metadata.display, columns: ["title", "owner"] },
      relations: [
        { field: "owner", entity: "people", kind: "one", accessible: true },
      ],
    };
    const person = {
      ...metadata,
      name: "people",
      schema: { type: "object", properties: { label: { type: "string" } } },
      display: { ...metadata.display, title: "label" },
      relations: [],
      operations: ["read"],
    };
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: null, operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata"))
        return new Response(
          JSON.stringify(path.includes("/people/") ? person : withRelation),
        );
      const request = JSON.parse(String(init?.body)) as Record<string, unknown>;
      expect(request.expand).toEqual(["owner"]);
      return new Response(
        JSON.stringify({
          items: [
            {
              id: "task-1",
              revision: 1,
              schema_version: 1,
              created_at: "2026-01-01T00:00:00Z",
              updated_at: "2026-01-02T00:00:00Z",
              data: { title: "Task", owner: "person-1" },
              expand: { owner: { id: "person-1", data: { label: "Ada" } } },
            },
          ],
          next_cursor: "",
          total: 1,
        }),
      );
    });
    vi.stubGlobal("fetch", fetcher);
    const client = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const router = createAppRouter(
      {
        config: { auth_disabled: true } as never,
        manager: null,
        queryClient: client,
      },
      createMemoryHistory({ initialEntries: ["/e/tasks"] }),
    );
    render(
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("Ada")).toBeTruthy();
    client.clear();
    vi.unstubAllGlobals();
  });
});
