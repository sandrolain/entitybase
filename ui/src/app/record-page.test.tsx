import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createAppRouter } from "./router";

const meta = {
  name: "tasks",
  version: 1,
  label: "Tasks",
  schema: { type: "object", properties: { title: { type: "string" } } },
  display: { label: null, title: "title", columns: [], order: [] },
  relations: [],
  files: [],
  secrets: [],
  search: [],
  indexes: [],
  unindexed: false,
  trash: true,
  operations: ["read", "create"],
};
const record = (revision: number, title: string) => ({
  id: "1",
  revision,
  schema_version: 1,
  created_at: "2026-01-01T00:00:00Z",
  updated_at: "2026-01-02T00:00:00Z",
  data: { title },
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function mount(fetcher: typeof fetch, path = "/e/tasks/1") {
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
    createMemoryHistory({ initialEntries: [path] }),
  );
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return client;
}
const metadataResponse = () => new Response(JSON.stringify(meta));
const permissionResponse = (update = true) =>
  new Response(
    JSON.stringify({
      operations: { read: true, update, delete: false, reveal: false },
    }),
  );

describe("record page", () => {
  it("pins the base and revision at first edit across a background refetch", async () => {
    let revision = 3;
    let title = "before";
    const patches: Array<{ match: string | null; body: string }> = [];
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: "Tasks", operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata")) return metadataResponse();
      if (path.endsWith("/permissions")) return permissionResponse();
      if (init?.method === "PATCH") {
        patches.push({
          match: new Headers(init.headers).get("If-Match"),
          body: String(init.body),
        });
        return new Response(null, { status: 204 });
      }
      return new Response(JSON.stringify(record(revision, title)));
    });
    const client = mount(fetcher as unknown as typeof fetch);
    const field = await screen.findByLabelText("title");
    fireEvent.change(field, { target: { value: "mine" } });
    revision = 4;
    title = "someone else";
    await client.invalidateQueries({
      queryKey: ["app", "record", "tasks", "1"],
    });
    await waitFor(() =>
      expect(
        fetcher.mock.calls.filter(([url]) => String(url).includes("/tasks/1"))
          .length,
      ).toBeGreaterThan(1),
    );
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(patches).toHaveLength(1));
    const savedPatch = patches[0];
    expect(savedPatch?.match).toBe('"3"');
    expect(savedPatch?.body).toContain('"value":"mine"');
  });

  it("shows a readable record in a read-only form when updates are denied", async () => {
    const fetcher = vi.fn(async (path: string) => {
      if (path === "/api/v1/entities")
        return new Response(
          JSON.stringify({
            items: [{ name: "tasks", label: "Tasks", operations: ["read"] }],
          }),
        );
      if (path.endsWith("/metadata")) return metadataResponse();
      if (path.endsWith("/permissions")) return permissionResponse(false);
      return new Response(JSON.stringify(record(1, "visible")));
    });
    mount(fetcher as unknown as typeof fetch);
    expect(await screen.findByText("title · read only")).toBeTruthy();
    expect(screen.getAllByText("visible")).toHaveLength(2);
    expect(screen.queryByLabelText("title")).toBeNull();
    expect(screen.queryByRole("button", { name: "Save changes" })).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  const entities = () =>
    new Response(
      JSON.stringify({
        items: [
          { name: "tasks", label: "Tasks", operations: ["read", "create"] },
        ],
      }),
    );

  it("opens the new record without asking to leave the page", async () => {
    const confirm = vi.fn(() => false);
    vi.stubGlobal("confirm", confirm);
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities") return entities();
      if (path.endsWith("/metadata")) return metadataResponse();
      if (path.endsWith("/permissions")) return permissionResponse();
      if (init?.method === "POST")
        return new Response(JSON.stringify(record(1, "fresh")), {
          status: 201,
        });
      return new Response(JSON.stringify(record(1, "fresh")));
    });
    mount(fetcher as unknown as typeof fetch, "/e/tasks/new");
    fireEvent.change(await screen.findByLabelText("title"), {
      target: { value: "fresh" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Create record" }));
    expect(await screen.findByRole("heading", { name: "fresh" })).toBeTruthy();
    expect(confirm).not.toHaveBeenCalled();
  });

  it("asks which value to keep when both sides changed a field", async () => {
    let revision = 3;
    let title = "before";
    const patches: Array<{ match: string | null; body: string }> = [];
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      if (path === "/api/v1/entities") return entities();
      if (path.endsWith("/metadata")) return metadataResponse();
      if (path.endsWith("/permissions")) return permissionResponse();
      if (init?.method === "PATCH") {
        const match = new Headers(init.headers).get("If-Match");
        patches.push({ match, body: String(init.body) });
        return match === `"${revision}"`
          ? new Response(null, { status: 204 })
          : new Response(JSON.stringify({ title: "Changed" }), { status: 412 });
      }
      return new Response(JSON.stringify(record(revision, title)));
    });
    mount(fetcher as unknown as typeof fetch);
    fireEvent.change(await screen.findByLabelText("title"), {
      target: { value: "mine" },
    });
    revision = 4;
    title = "theirs";
    const save = screen.getByRole("button", { name: "Save changes" });
    fireEvent.click(save);
    const yours = await screen.findByLabelText('Yours: "mine"');
    expect((save as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(yours);
    fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
    await waitFor(() => expect(patches).toHaveLength(2));
    expect(patches[1]?.match).toBe('"4"');
    expect(patches[1]?.body).toContain('"value":"mine"');
  });

  it("lets a user delete a record that they cannot change", async () => {
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const methods: string[] = [];
    const fetcher = vi.fn(async (path: string, init?: RequestInit) => {
      methods.push(init?.method ?? "GET");
      if (path === "/api/v1/entities") return entities();
      if (path.endsWith("/metadata")) return metadataResponse();
      if (path.endsWith("/permissions"))
        return new Response(
          JSON.stringify({
            operations: {
              read: true,
              update: false,
              delete: true,
              reveal: false,
            },
          }),
        );
      if (init?.method === "DELETE") return new Response(null, { status: 204 });
      if (path.endsWith("/query"))
        return new Response(
          JSON.stringify({ items: [], next_cursor: "", total: 0 }),
        );
      return new Response(JSON.stringify(record(1, "old")));
    });
    mount(fetcher as unknown as typeof fetch);
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete record" }),
    );
    await waitFor(() => expect(methods).toContain("DELETE"));
    expect(await screen.findByRole("link", { name: "New" })).toBeTruthy();
  });
});
