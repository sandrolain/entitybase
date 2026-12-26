import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import projects from "../../deploy/compose/entities/projects.json";
import reminders from "../../deploy/compose/entities/reminders.json";
import tasks from "../../deploy/compose/entities/tasks.json";
import { hasDrafts, readDraft, writeDraft } from "./drafts";
import { definitionProblem } from "./entity-editor";
import type { JsonObject } from "./json-document";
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
const editor = async () => {
  fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
  return screen.getByRole<HTMLTextAreaElement>("textbox", {
    name: "Definition",
  });
};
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

describe("visual editor", () => {
  const field = (name: RegExp) => screen.findByRole("button", { name });
  const input = (name: string) =>
    screen.getByRole<HTMLInputElement>("textbox", { name });
  const check = (name: string) =>
    screen.getByRole<HTMLInputElement>("checkbox", { name });
  const saved = async () => JSON.parse((await editor()).value).schema;

  it("edits a field without touching the rest", async () => {
    open();
    const row = await field(/^n integer$/);
    fireEvent.click(row);
    expect(input("Maximum").value).toBe("9007199254740993");
    type(input("Minimum"), "1");
    fireEvent.click(check("Required"));
    fireEvent.click(check("Can be null"));
    const area = await editor();
    expect(area.value).toContain('"maximum": 9007199254740993');
    expect(JSON.parse(area.value).schema).toMatchObject({
      required: ["n"],
      properties: { n: { type: ["integer", "null"], minimum: 1 } },
    });
  });

  it("does not apply a wrong value and says so", async () => {
    open();
    fireEvent.click(await field(/^n integer$/));
    type(input("Maximum"), "ten");
    expect(screen.getByRole("alert").textContent).toContain("Not applied");
    expect(screen.getByText("No changes.")).toBeTruthy();
  });

  it("adds, renames and deletes a field, and undoes each step", async () => {
    open();
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    const name = input("Name");
    expect(document.activeElement).toBe(name);
    type(name, "n");
    fireEvent.blur(name);
    expect(screen.getByRole("alert").textContent).toContain("Another field");
    type(name, "title");
    fireEvent.keyDown(name, { key: "Enter" });
    expect(document.activeElement).toBe(name);
    await field(/^title string$/);
    fireEvent.click(button("Delete field"));
    expect(screen.queryByRole("button", { name: /^title/ })).toBeNull();
    fireEvent.click(button("Undo"));
    await field(/^title string$/);
    fireEvent.click(button("Undo"));
    await field(/^field_1 string$/);
  });

  it("asks before a type change drops settings", async () => {
    open();
    fireEvent.click(await field(/^n integer$/));
    const select = screen.getByRole("combobox", { name: "Type" });
    confirm.mockReturnValue(false);
    type(select, "string");
    expect(confirm.mock.calls[0]?.[0]).toContain("maximum");
    expect(screen.getByText("No changes.")).toBeTruthy();
    confirm.mockReturnValue(true);
    type(select, "string");
    expect((await saved()).properties.n).toEqual({ type: "string" });
  });

  it("edits nested objects and lists", async () => {
    open("/new-entity");
    fireEvent.click(await screen.findByRole("button", { name: "Add field" }));
    const select = () => screen.getAllByRole("combobox", { name: "Type" });
    type(select()[0] as HTMLElement, "array");
    type(select()[1] as HTMLElement, "object");
    fireEvent.click(
      screen.getAllByRole("button", { name: "Add field" })[0] as HTMLElement,
    );
    // The server ignores read-only inside lists, so only one box is offered.
    expect(screen.getAllByRole("checkbox", { name: "Read-only" })).toHaveLength(
      1,
    );
    expect((await saved()).properties.field_1).toEqual({
      type: "array",
      items: { type: "object", properties: { field_1: { type: "string" } } },
    });
  });

  it("is blocked while the JSON has an error", async () => {
    open();
    const area = await editor();
    type(area, "{");
    expect(button("Fields").disabled).toBe(true);
    type(area, '{"name":"tasks","rules":{},"schema":{"type":"string"}}');
    fireEvent.click(button("Fields"));
    expect(screen.getByText(/is not an object/)).toBeTruthy();
    expect(screen.getByText(/Only in the JSON view: rules/)).toBeTruthy();
  });

  it("opens an advanced field in the JSON view", async () => {
    open();
    const area = await editor();
    type(
      area,
      '{"name":"tasks","schema":{"type":"object","properties":{"a":{"anyOf":[]}}}}',
    );
    fireEvent.click(button("Format"));
    fireEvent.click(button("Fields"));
    fireEvent.click(await field(/^a advanced$/));
    fireEvent.click(button("Edit in JSON"));
    const json = screen.getByRole<HTMLTextAreaElement>("textbox", {
      name: "Definition",
    });
    expect(document.activeElement).toBe(json);
    expect(json.value.slice(json.selectionStart)).toMatch(/^\{\s+"anyOf"/);
  });

  const everyType = {
    type: "object",
    required: ["text", "place"],
    properties: {
      text: {
        type: ["string", "null"],
        description: "A text",
        minLength: 1,
        maxLength: 9,
        pattern: "^[a-z]+$",
        enum: ["a", "b", null],
      },
      count: { type: "integer", minimum: 1, maximum: 5, enum: [1, 2] },
      price: {
        type: "number",
        exclusiveMinimum: 0.5,
        exclusiveMaximum: 9.5,
        multipleOf: 0.5,
      },
      done: { type: "boolean", readOnly: true },
      tags: {
        type: "array",
        minItems: 1,
        maxItems: 3,
        uniqueItems: true,
        items: { type: "string", format: "email" },
      },
      place: {
        type: "object",
        required: ["city"],
        properties: { city: { type: "string", readOnly: true } },
      },
    },
  };

  it.each([
    ["projects", projects.schema],
    ["tasks", tasks.schema],
    ["reminders", reminders.schema],
    ["every type", everyType],
  ])("builds the schema of %s from nothing", async (_, target) => {
    open("/new-entity");
    await screen.findByRole("button", { name: "Add field" });
    const labels: Record<string, string> = {
      description: "Description",
      minLength: "Minimum length",
      maxLength: "Maximum length",
      pattern: "Pattern",
      format: "Format",
      minimum: "Minimum",
      maximum: "Maximum",
      exclusiveMinimum: "Greater than",
      exclusiveMaximum: "Less than",
      multipleOf: "Multiple of",
      minItems: "Minimum items",
      maxItems: "Maximum items",
      enum: "Allowed values",
    };
    // A group's own controls come before those of the groups inside it.
    const fill = (group: HTMLElement, schema: JsonObject) => {
      const ui = within(group);
      const first = (role: string, name: string) =>
        ui.getAllByRole(role, { name })[0] as HTMLElement;
      const [kind, empty] = [schema.type].flat();
      type(first("combobox", "Type"), String(kind));
      if (empty) fireEvent.click(first("checkbox", "Can be null"));
      for (const [key, value] of Object.entries(schema)) {
        if (key === "type" || key === "required") continue;
        if (key === "readOnly") fireEvent.click(first("checkbox", "Read-only"));
        else if (key === "uniqueItems")
          fireEvent.click(first("checkbox", "No repeated items"));
        else if (key === "items")
          fill(first("group", "Each item"), value as JsonObject);
        else if (key === "properties")
          build(first("group", "Fields of this object"), schema);
        else {
          const label = labels[key];
          if (!label) throw new Error(`No control for ${key}`);
          const control = first(
            key === "format" ? "combobox" : "textbox",
            label,
          );
          type(
            control,
            Array.isArray(value)
              ? value.filter((item) => item !== null).join("\n")
              : String(value),
          );
          fireEvent.blur(control);
        }
      }
    };
    const build = (group: HTMLElement, schema: JsonObject) => {
      for (const [name, field] of Object.entries(
        schema.properties as JsonObject,
      )) {
        fireEvent.click(
          within(group)
            .getAllByRole("button", { name: "Add field" })
            .at(-1) as HTMLElement,
        );
        const input = document.activeElement as HTMLInputElement;
        type(input, name);
        fireEvent.blur(input);
        const settings = within(group).getByRole("group", {
          name: `Settings of ${name}`,
        });
        if ((schema.required as string[]).includes(name))
          fireEvent.click(
            within(settings).getAllByRole("checkbox", {
              name: "Required",
            })[0] as HTMLElement,
          );
        fill(settings, field as JsonObject);
      }
    };
    build(document.body, target as unknown as JsonObject);
    const result = await saved();
    const sorted = (schema: JsonObject) => ({
      ...schema,
      required: [...(schema.required as string[])].sort(),
    });
    expect(sorted(result)).toEqual(sorted(target as unknown as JsonObject));
    expect(Object.keys(result.properties)).toEqual(
      Object.keys(target.properties),
    );
  });
});
