import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  createRootRoute,
  createRouter,
  RouterProvider,
} from "@tanstack/react-router";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { readDraft, writeDraft } from "./drafts";
import { PermissionsSection } from "./permissions-section";

const definition = {
  name: "tasks",
  schema: { type: "object", properties: {} },
  rules: { delete: "public", restore: "public", reveal: "public" },
};
let operations: unknown[];
let accessAnswer: (() => void) | null;

beforeEach(() => {
  sessionStorage.clear();
  accessAnswer = null;
  operations = [
    { operation: "read", kind: "public", roles: [] },
    { operation: "create", kind: "none", roles: [] },
    { operation: "update", kind: "none", roles: [] },
    { operation: "delete", kind: "public", roles: [] },
    { operation: "restore", kind: "public", roles: [] },
    { operation: "reveal", kind: "public", roles: [] },
  ];
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string) => {
      if (path === "/_admin/v1/me")
        return Promise.resolve(
          new Response(JSON.stringify({ subject: "anna", can_publish: true })),
        );
      if (path === "/_admin/v1/entities/tasks/permissions/test") {
        const promise = new Promise<Response>((resolve) => {
          accessAnswer = () =>
            resolve(
              new Response(
                JSON.stringify({
                  operations: [
                    { operation: "read", result: "yes", depends_on: [] },
                  ],
                }),
              ),
            );
        });
        return promise;
      }
      if (path === "/_admin/v1/entities/tasks/permissions")
        return Promise.resolve(
          new Response(
            JSON.stringify({ version: 3, operations, known_roles: ["staff"] }),
          ),
        );
      if (path === "/_admin/v1/entities/tasks")
        return Promise.resolve(
          new Response(
            JSON.stringify({
              name: "tasks",
              version: 3,
              status: "active",
              definition,
              hash: "h",
              created_at: "2026-01-01T00:00:00Z",
              versions: [
                {
                  name: "tasks",
                  version: 3,
                  status: "active",
                  definition,
                  hash: "h",
                  created_at: "2026-01-01T00:00:00Z",
                },
              ],
            }),
          ),
        );
      return Promise.resolve(new Response("{}"));
    }),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function open(writes = true) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const config = { auth_disabled: true, writes };
  const root = createRootRoute({
    component: () => (
      <PermissionsSection
        config={config}
        name="tasks"
        version={3}
        definition={definition}
      />
    ),
  });
  const router = createRouter({ routeTree: root });
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}
const last = <T,>(items: T[]) => {
  const item = items.at(-1);
  if (!item) throw new Error("Expected a matching element");
  return item;
};
const button = (name: string) =>
  last(screen.getAllByRole<HTMLButtonElement>("button", { name }));
const groupInput = () =>
  last(
    screen.getAllByRole<HTMLInputElement>("combobox", { name: "Add a group" }),
  );
const addGroup = (group: string) => {
  fireEvent.change(groupInput(), { target: { value: group } });
  fireEvent.click(button("Add group"));
};

describe("permissions section", () => {
  it("uses Same as delete for restore and hides operations missing from the answer", async () => {
    operations = operations.filter(
      (item) =>
        !["delete", "reveal"].includes(
          (item as { operation: string }).operation,
        ),
    );
    open();
    await screen.findByRole("heading", { name: "Edit permissions" });
    expect(screen.queryByRole("rowheader", { name: "Delete" })).toBeNull();
    expect(screen.queryByRole("rowheader", { name: "Reveal" })).toBeNull();
    fireEvent.change(screen.getByLabelText("Restore"), {
      target: { value: "none" },
    });
    expect(
      screen.getByLabelText("Restore").querySelector("option:checked")
        ?.textContent,
    ).toBe("Same as delete");
  });

  it("saves a group with a comma as one group in the draft", async () => {
    open();
    await screen.findByRole("heading", { name: "Edit permissions" });
    fireEvent.change(screen.getByLabelText("Read"), {
      target: { value: "roles" },
    });
    addGroup("sales, west");
    fireEvent.click(button("Save draft and review"));
    await waitFor(() =>
      expect(readDraft("anna", "tasks")?.text).toContain("sales, west"),
    );
  });

  it("does not overwrite an existing draft", async () => {
    writeDraft("anna", "tasks", {
      text: "existing draft",
      base: 3,
      savedAt: "2026-01-01T00:00:00Z",
    });
    open();
    await screen.findByRole("heading", { name: "Edit permissions" });
    fireEvent.change(screen.getByLabelText("Read"), {
      target: { value: "none" },
    });
    fireEvent.click(button("Save draft and review"));
    expect(await screen.findByText(/already exists/)).toBeTruthy();
    expect(readDraft("anna", "tasks")?.text).toBe("existing draft");
  });

  it("shows no edit part to a read only user", async () => {
    open(false);
    await screen.findByRole("heading", { name: "Permissions" });
    expect(
      screen.queryByRole("heading", { name: "Edit permissions" }),
    ).toBeNull();
  });

  it("ignores a late access answer after groups change", async () => {
    open(false);
    await screen.findByRole("heading", { name: "Test access" });
    fireEvent.click(button("Test access"));
    expect(button("Test access").disabled).toBe(true);
    addGroup("new group");
    accessAnswer?.();
    await waitFor(() => expect(button("Test access").disabled).toBe(false));
    expect(screen.queryByText(/Read:/)).toBeNull();
  });
});
