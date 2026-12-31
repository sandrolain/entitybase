import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { BulkActions, bulkFields } from "./bulk-actions";
import type { EntityMetadata } from "./data-api";
import type { AppRecord } from "./records-api";

const metadata = {
  name: "tasks",
  version: 1,
  label: "Tasks",
  schema: {
    type: "object",
    properties: {
      title: { type: "string" },
      state: { type: "string", enum: ["open", "done"] },
      score: { type: "integer" },
      tags: { type: "array", items: { type: "string" } },
      object: { type: "object", properties: {} },
      locked: { type: "string", readOnly: true },
      secret: { type: "string" },
      file: { type: "string" },
      owner: { type: "string" },
    },
    required: ["title"],
  },
  display: { label: null, title: "title", columns: [], order: [] },
  relations: [
    { field: "owner", entity: "people", kind: "one", accessible: true },
  ],
  files: [{ field: "file", max_size: 1, max_count: 1, content_types: [] }],
  secrets: [{ field: "secret", mode: "server", max_size: 1 }],
  search: [],
  indexes: [],
  unindexed: false,
  trash: false,
  operations: ["read", "update", "delete"],
  assigned: ["state"],
} as EntityMetadata;
const record = (id: string, revision: number): AppRecord => ({
  id,
  revision,
  schema_version: 1,
  created_at: "",
  updated_at: "",
  data: { title: `Title ${id}` },
});
const defaults = (
  overrides: Partial<React.ComponentProps<typeof BulkActions>> = {},
) => ({
  entity: "tasks",
  metadata,
  records: [record("a", 7), record("b", 8)],
  selected: ["a", "b"],
  onClear: vi.fn(),
  onSuccess: vi.fn(),
  authDisabled: true,
  reload: vi.fn(),
  canUpdate: true,
  canDelete: true,
  ...overrides,
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("bulk actions", () => {
  it("offers only supported top-level fields", () => {
    expect(bulkFields(metadata).map((field) => field.name)).toEqual([
      "title",
      "score",
      "owner",
    ]);
  });

  it("sends one atomic batch with list revisions and confirms permanent deletes", async () => {
    const fetcher = vi.fn(
      async (_path: string, _init?: RequestInit) =>
        new Response(JSON.stringify({ results: [] })),
    );
    vi.stubGlobal("fetch", fetcher);
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    render(<BulkActions {...defaults({ selected: ["a"] })} />);
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(fetcher).toHaveBeenCalledTimes(1));
    expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/batch");
    expect(JSON.parse(String(fetcher.mock.calls[0]?.[1]?.body))).toEqual({
      operations: [{ op: "delete", entity: "tasks", id: "a", if_match: 7 }],
    });
    expect(window.confirm).toHaveBeenCalledWith("Delete 1 record permanently?");
  });

  it.each([
    ["no answer", () => Promise.reject(new TypeError("Failed to fetch"))],
    ["a gateway error", async () => new Response(null, { status: 502 })],
  ])("does not claim that nothing changed after %s", async (_, reply) => {
    vi.stubGlobal("fetch", vi.fn(reply));
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const onSuccess = vi.fn();
    render(<BulkActions {...defaults({ onSuccess })} />);
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await screen.findByText(/may have been applied: reload the list/);
    expect(screen.queryByText(/Nothing was changed/)).toBeNull();
    expect(onSuccess).not.toHaveBeenCalled();
  });

  it("sets an enum field in the same request and calls success", async () => {
    const fetcher = vi.fn(
      async (_path: string, _init?: RequestInit) =>
        new Response(JSON.stringify({ results: [] })),
    );
    vi.stubGlobal("fetch", fetcher);
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const onSuccess = vi.fn();
    render(<BulkActions {...defaults({ onSuccess })} />);
    fireEvent.click(screen.getByRole("button", { name: "Set a field" }));
    fireEvent.change(screen.getByLabelText("Field"), {
      target: { value: "score" },
    });
    fireEvent.change(screen.getByLabelText("score"), {
      target: { value: "42" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(onSuccess).toHaveBeenCalled());
    expect(JSON.parse(String(fetcher.mock.calls[0]?.[1]?.body))).toEqual({
      operations: [
        {
          op: "update",
          entity: "tasks",
          id: "a",
          if_match: 7,
          merge: { score: 42 },
        },
        {
          op: "update",
          entity: "tasks",
          id: "b",
          if_match: 8,
          merge: { score: 42 },
        },
      ],
    });
  });

  it("keeps selection and identifies the failed record with a reload action", async () => {
    const fetcher = vi.fn(
      async () =>
        new Response(JSON.stringify({ title: "Conflict", index: 1 }), {
          status: 412,
        }),
    );
    vi.stubGlobal("fetch", fetcher);
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const reload = vi.fn();
    render(<BulkActions {...defaults({ reload })} />);
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Title b: The record changed. Reload and try again.",
    );
    fireEvent.click(screen.getByRole("button", { name: "Reload" }));
    expect(reload).toHaveBeenCalledOnce();
    expect(screen.getByText("2 selected")).toBeTruthy();
  });

  it("disables actions over 100 and while a request is pending", async () => {
    let finish!: (response: Response) => void;
    const fetcher = vi.fn(
      () =>
        new Promise<Response>((resolve) => {
          finish = resolve;
        }),
    );
    vi.stubGlobal("fetch", fetcher);
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const many = Array.from({ length: 101 }, (_, index) =>
      record(String(index), 1),
    );
    const { rerender } = render(
      <BulkActions
        {...defaults({ records: many, selected: many.map((item) => item.id) })}
      />,
    );
    expect(screen.getByText(/Select at most 100 records/)).toBeTruthy();
    expect(
      (screen.getByRole("button", { name: "Delete" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    rerender(<BulkActions {...defaults({ selected: ["a"] })} />);
    fireEvent.click(screen.getByRole("button", { name: "Delete" }));
    await waitFor(() => expect(fetcher).toHaveBeenCalledOnce());
    expect(
      (screen.getByRole("button", { name: "Delete" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    finish(new Response(JSON.stringify({ results: [] })));
  });

  it("sets a checkbox to no without touching it", async () => {
    const bodies: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init: RequestInit) => {
        bodies.push(String(init.body));
        return new Response(JSON.stringify({ results: [] }), {
          headers: { "Content-Type": "application/json" },
        });
      }),
    );
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const schema = {
      type: "object",
      properties: { featured: { type: "boolean" } },
    };
    render(
      <BulkActions {...defaults({ metadata: { ...metadata, schema } })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Set a field" }));
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toContain('"merge":{"featured":false}');
  });

  it("tells a null value from a removed one", async () => {
    const bodies: string[] = [];
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_url: string, init: RequestInit) => {
        bodies.push(String(init.body));
        return new Response(JSON.stringify({ results: [] }), {
          headers: { "Content-Type": "application/json" },
        });
      }),
    );
    vi.stubGlobal(
      "confirm",
      vi.fn(() => true),
    );
    const schema = {
      type: "object",
      properties: { level: { enum: ["low", null] } },
    };
    render(
      <BulkActions {...defaults({ metadata: { ...metadata, schema } })} />,
    );
    fireEvent.click(screen.getByRole("button", { name: "Set a field" }));
    const choice = screen.getByLabelText("level") as HTMLSelectElement;
    const empty = [...choice.options].find((item) => item.text === "null");
    fireEvent.change(choice, { target: { value: empty?.value } });
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(bodies).toHaveLength(1));
    expect(bodies[0]).toContain(
      '"json_patch":[{"op":"add","path":"/level","value":null}]',
    );
    fireEvent.click(screen.getByRole("button", { name: "Clear the value" }));
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    await waitFor(() => expect(bodies).toHaveLength(2));
    expect(bodies[1]).toContain('"merge":{"level":null}');
  });
});
