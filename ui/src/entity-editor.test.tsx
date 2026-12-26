import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { hasDrafts, readDraft, writeDraft } from "./drafts";
import { definitionProblem } from "./entity-editor";
import { createAppRouter } from "./router";

const published =
  '{"name":"tasks","schema":{"type":"object","properties":{"n":{"type":"integer","maximum":9007199254740993}}}}';
let subject: string;
let version: number;
const confirm = vi.fn();

beforeEach(() => {
  subject = "anna";
  version = 3;
  sessionStorage.clear();
  confirm.mockReset().mockReturnValue(true);
  vi.stubGlobal("confirm", confirm);
  vi.stubGlobal(
    "fetch",
    vi.fn((path: string) => {
      const entity = `{"name":"tasks","version":${version},"status":"active","definition":${published},"hash":"h","created_at":"2026-01-01T00:00:00Z"`;
      const body =
        path === "/_admin/v1/me"
          ? JSON.stringify({ subject, can_publish: true })
          : path === "/_admin/v1/entities/tasks"
            ? `${entity},"versions":[${entity}}]}`
            : `[${entity}}]`;
      return Promise.resolve(new Response(body));
    }),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function open(path = "/entities/tasks/edit") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, structuralSharing: false } },
  });
  const router = createAppRouter(
    {
      config: { auth_disabled: true, writes: true },
      manager: null,
      queryClient,
    },
    createMemoryHistory({ initialEntries: [path] }),
  );
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}
const editor = () =>
  screen.findByRole<HTMLTextAreaElement>("textbox", { name: "Definition" });
const type = (element: HTMLElement, value: string) =>
  fireEvent.change(element, { target: { value } });
const button = (name: string) =>
  screen.getByRole<HTMLButtonElement>("button", { name });

describe("definition editor", () => {
  it("opens the published definition unchanged and writes no draft", async () => {
    open();
    const area = await editor();
    expect(area.value.replaceAll(/\s/g, "")).toBe(published);
    expect(screen.getByText("No changes.")).toBeTruthy();
    expect(hasDrafts()).toBe(false);
    expect(button("Undo").disabled).toBe(true);
  });

  it("starts a new entity from a minimal definition", async () => {
    open("/new-entity");
    expect(JSON.parse((await editor()).value)).toEqual({
      name: "",
      schema: { type: "object", properties: {} },
    });
  });

  it("shows where the error is, moves there, and keeps the text", async () => {
    open();
    const area = await editor();
    type(area, '{\n  "name": tasks\n}');
    expect(
      screen.getByText("Line 2, column 11: This is not a JSON value."),
    ).toBeTruthy();
    expect(area.getAttribute("aria-invalid")).toBe("true");
    expect(button("Format").disabled).toBe(true);
    fireEvent.click(button("Go to error"));
    expect(document.activeElement).toBe(area);
    expect(area.selectionStart).toBe(12);
    expect(area.value).toBe('{\n  "name": tasks\n}');
  });

  it("checks the size and the kind of the whole definition", () => {
    expect(definitionProblem("[]")?.message).toContain("object");
    expect(definitionProblem("1.0")?.message).toContain("object");
    const large = `{"a":"${"è".repeat(131_072)}"}`;
    expect(definitionProblem(large)?.message).toContain("256 KiB");
    expect(definitionProblem('{"a":1}')).toBeNull();
  });

  it("undoes and redoes from buttons, keys and the browser menu", async () => {
    open();
    const area = await editor();
    const original = area.value;
    type(area, '{"a":1}');
    fireEvent.click(button("Format"));
    expect(area.value).toBe('{\n  "a": 1\n}');
    fireEvent.keyDown(area, { key: "z", ctrlKey: true });
    expect(area.value).toBe('{"a":1}');
    fireEvent(
      area,
      new InputEvent("beforeinput", {
        inputType: "historyUndo",
        cancelable: true,
        bubbles: true,
      }),
    );
    expect(area.value).toBe(original);
    fireEvent.keyDown(area, { key: "Z", metaKey: true, shiftKey: true });
    expect(area.value).toBe('{"a":1}');
    fireEvent.click(button("Discard changes"));
    expect(area.value).toBe(original);
    expect(hasDrafts()).toBe(false);
    fireEvent.click(button("Undo"));
    expect(area.value).toBe('{"a":1}');
  });

  it("offers a draft again and keeps the version it started from", async () => {
    open();
    type(await editor(), '{"draft":');
    cleanup();
    version = 5;
    open();
    expect(
      await screen.findByText(/started from version 3, and version 5/),
    ).toBeTruthy();
    expect(screen.queryByRole("textbox")).toBeNull();
    fireEvent.click(button("Continue with the draft"));
    expect((await editor()).value).toBe('{"draft":');
    expect(readDraft("anna", "tasks")?.base).toBe(3);
    fireEvent.click(button("Discard changes"));
    expect(hasDrafts()).toBe(false);
    fireEvent.click(button("Undo"));
    expect(readDraft("anna", "tasks")?.base).toBe(3);
  });

  it("deletes a refused draft", async () => {
    writeDraft("anna", "tasks", {
      text: "x",
      base: 3,
      savedAt: "2026-01-01T00:00:00Z",
    });
    open();
    fireEvent.click(
      await screen.findByRole("button", { name: "Delete the draft" }),
    );
    expect((await editor()).value).toContain('"tasks"');
    expect(hasDrafts()).toBe(false);
  });

  it("never offers the draft of another user or of another entity", async () => {
    const draft = { text: "x", base: 3, savedAt: "2026-01-01T00:00:00Z" };
    writeDraft("bruno", "tasks", draft);
    writeDraft("anna", "projects", draft);
    writeDraft("anna", null, draft);
    open();
    expect((await editor()).value).toContain('"tasks"');
  });

  it("warns when the browser cannot store the draft", async () => {
    open();
    const area = await editor();
    const setItem = vi
      .spyOn(Storage.prototype, "setItem")
      .mockImplementation(() => {
        throw new DOMException("full", "QuotaExceededError");
      });
    type(area, "{}");
    expect((await screen.findByRole("alert")).textContent).toContain(
      "could not save the draft",
    );
    setItem.mockRestore();
  });

  it("asks before leaving only when there are changes", async () => {
    const router = open();
    const area = await editor();
    type(area, "{}");
    confirm.mockReturnValue(false);
    // A refused navigation never settles.
    await act(async () => {
      fireEvent.click(screen.getByRole("link", { name: "Deliveries" }));
    });
    expect(confirm).toHaveBeenCalledOnce();
    expect(router.state.location.pathname).toBe("/entities/tasks/edit");
    fireEvent.click(button("Undo"));
    await act(() => router.navigate({ to: "/entities" }));
    expect(confirm).toHaveBeenCalledOnce();
    expect(router.state.location.pathname).toBe("/entities");
  });

  it("starts from the current version, not from a cached one", async () => {
    const router = open("/entities/tasks");
    await screen.findByText(/Definition · version 3/);
    version = 4;
    await act(() =>
      router.navigate({
        to: "/entities/$name/edit",
        params: { name: "tasks" },
      }),
    );
    type(await editor(), "{}");
    expect(readDraft("anna", "tasks")?.base).toBe(4);
  });
});
