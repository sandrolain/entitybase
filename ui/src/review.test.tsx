import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { hasDrafts, readDraft, writeDraft } from "./drafts";
import { createAppRouter } from "./router";

const definition = (fields: string) =>
  `{"name":"tasks","schema":{"type":"object","properties":{${fields}}}}`;
const FIRST = definition('"n":{"type":"integer","maximum":9007199254740993}');
const SECOND = definition('"n":{"type":"integer"}');
const OTHER = definition('"n":{"type":"string"}');

interface Call {
  method: string;
  path: string;
  body: string;
  ifMatch: string | null;
}
type Reply = () => Response | Promise<Response>;
/** What the fake server has published, and its answers to the writes. */
let server: { version: number; text: string } | null;
let onCheck: Reply;
let onPublish: Reply;
let onRead: (() => void) | null;
let calls: Call[];

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status });
const problem = (status: number, title: string, details = {}) =>
  json(status, { title, status, ...details });
const clean = () => json(200, { count: 0, examples: [] });
const accept = (text: string) => () => {
  server = { version: (server?.version ?? 0) + 1, text };
  return json(200, { name: "tasks", version: server.version });
};
const lost: Reply = () => Promise.reject(new TypeError("Failed to fetch"));

beforeEach(() => {
  sessionStorage.clear();
  server = { version: 3, text: FIRST };
  onCheck = clean;
  onPublish = accept(SECOND);
  onRead = null;
  calls = [];
  vi.stubGlobal(
    "confirm",
    vi.fn(() => true),
  );
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init: RequestInit = {}) => {
      if (init.method === "POST" || init.method === "PUT") {
        calls.push({
          method: init.method,
          path,
          body: String(init.body),
          ifMatch: new Headers(init.headers).get("If-Match"),
        });
        return path.endsWith("/validate") ? onCheck() : onPublish();
      }
      if (path === "/_admin/v1/me")
        return json(200, { subject: "anna", can_publish: true });
      const entity = server
        ? `{"name":"tasks","version":${server.version},"status":"active","definition":${server.text},"hash":"h","created_at":"2026-01-01T00:00:00Z"`
        : null;
      if (path === "/_admin/v1/entities")
        return new Response(entity ? `[${entity}}]` : "[]");
      onRead?.();
      return entity
        ? new Response(`${entity},"versions":[${entity}}]}`)
        : problem(404, "Not Found");
    }),
  );
});
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function open(text: string, path = "/entities/tasks/edit") {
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
  await write(text);
  fireEvent.click(button("Review"));
  return router;
}
async function write(text: string) {
  fireEvent.click(await screen.findByRole("button", { name: "JSON" }));
  fireEvent.change(screen.getByRole("textbox", { name: "Definition" }), {
    target: { value: text },
  });
}
const button = (name: string | RegExp) =>
  screen.getByRole<HTMLButtonElement>("button", { name });
const publishButton = () =>
  screen.queryByRole<HTMLButtonElement>("button", { name: /^Publish/ });
const check = async () => {
  fireEvent.click(button("Check"));
  await waitFor(() => expect(button("Check")).toBeTruthy());
};
const publications = () =>
  calls.filter((call) => !call.path.endsWith("/validate"));
const draft = () => readDraft("anna", "tasks");

describe("review and publication", () => {
  it("publishes the checked text once and opens the new version", async () => {
    const router = await open(SECOND);
    const changes = screen.getByRole("region", { name: "Changes" });
    expect(changes.textContent).toContain(
      '-         "maximum": 9007199254740993',
    );
    expect(publishButton()).toBeNull();
    await check();
    await screen.findByText("No problems found.");
    fireEvent.click(button("Publish version 4"));
    await screen.findByText(/Version 4 is published/);
    expect(router.state.location.pathname).toBe("/entities/tasks");
    expect(screen.getByText("Version 4 (current)")).toBeTruthy();
    expect(calls).toEqual([
      {
        method: "POST",
        path: "/_admin/v1/entities/tasks/validate",
        body: SECOND,
        ifMatch: '"3"',
      },
      {
        method: "PUT",
        path: "/_admin/v1/entities/tasks",
        body: SECOND,
        ifMatch: '"3"',
      },
    ]);
    expect(hasDrafts()).toBe(false);
    expect(window.confirm).not.toHaveBeenCalled();
  });

  it("asks for a new check after any change", async () => {
    await open(SECOND);
    await check();
    await write(OTHER);
    fireEvent.click(button("Review"));
    expect(screen.getByText(/has changed since this answer/)).toBeTruthy();
    expect(publishButton()).toBeNull();
    // Going back to the checked text makes the answer valid again.
    fireEvent.click(button("Undo"));
    expect(publishButton()).toBeTruthy();
  });

  it("does not publish what is already published", async () => {
    await open(` ${FIRST} `);
    expect(screen.getByText(/There is nothing to publish/)).toBeTruthy();
    expect(button("Check").disabled).toBe(true);
  });

  it("explains a wrong definition and failed rule tests", async () => {
    await open(SECOND);
    onCheck = () =>
      problem(422, "Invalid definition", {
        errors: [{ path: "", message: "schema must have properties" }],
      });
    await check();
    expect(await screen.findByText("schema must have properties")).toBeTruthy();
    onCheck = () =>
      problem(422, "Rule tests failed", {
        failures: [
          {
            entity: "tasks",
            test: "owner reads",
            operation: "read",
            expected: true,
            got: false,
          },
        ],
      });
    await check();
    expect(
      await screen.findByText(
        "owner reads: read should be allowed, but it is refused",
      ),
    ).toBeTruthy();
    expect(publishButton()).toBeNull();
  });

  it("forces only after the entity name is typed", async () => {
    await open(SECOND);
    onCheck = () =>
      json(200, {
        count: 3,
        examples: [
          { id: "r1", errors: [{ path: "/n", message: "is too large" }] },
        ],
      });
    await check();
    await screen.findByText("3 problems in the existing records.");
    expect(
      screen.getByText(/The other 2 are in records of other/),
    ).toBeTruthy();
    expect(button("Publish anyway").disabled).toBe(true);
    const input = screen.getByRole("textbox", { name: /Type tasks/ });
    fireEvent.change(input, { target: { value: "task" } });
    fireEvent.submit(input.closest("form") as HTMLFormElement);
    expect(publications()).toEqual([]);
    fireEvent.change(input, { target: { value: "tasks" } });
    fireEvent.click(button("Publish anyway"));
    await screen.findByRole("link", { name: "Show the invalid records" });
    expect(publications()[0]?.path).toBe(
      "/_admin/v1/entities/tasks?force=true",
    );
  });

  it("shows the stored secrets before it deletes them", async () => {
    await open(SECOND);
    onCheck = () =>
      json(200, {
        count: 0,
        examples: [],
        removed_secrets: [{ field: "token", count: 2 }],
      });
    await check();
    expect(await screen.findByText(/2 values/)).toBeTruthy();
    expect(screen.getByText(/deleted for good/)).toBeTruthy();
    expect(screen.queryByText(/marked as invalid/)).toBeNull();
    expect(button("Publish anyway").disabled).toBe(true);
    const input = screen.getByRole("textbox", { name: /Type tasks/ });
    fireEvent.change(input, { target: { value: "tasks" } });
    fireEvent.click(button("Publish anyway"));
    await waitFor(() =>
      expect(publications()[0]?.path).toBe(
        "/_admin/v1/entities/tasks?force=true",
      ),
    );
  });

  it("shows values missing the new recovery recipient", async () => {
    await open(SECOND);
    onCheck = () =>
      json(200, {
        count: 0,
        examples: [],
        secret_recovery: [{ field: "token", count: 2 }],
      });
    await check();
    expect(
      await screen.findByText(/Values that the new recovery key cannot open/),
    ).toBeTruthy();
    expect(screen.getByText("entitybase secrets recipients")).toBeTruthy();
    expect(button("Publish anyway").disabled).toBe(true);
    const input = screen.getByRole("textbox", { name: /Type tasks/ });
    fireEvent.change(input, { target: { value: "tasks" } });
    fireEvent.click(button("Publish anyway"));
    await waitFor(() =>
      expect(publications()[0]?.path).toBe(
        "/_admin/v1/entities/tasks?force=true",
      ),
    );
  });

  it("never publishes over secrets in readable data", async () => {
    await open(SECOND);
    onCheck = () =>
      json(200, {
        count: 0,
        examples: [],
        secret_data: {
          count: 1,
          examples: [
            { id: "r1", errors: [{ path: "/token", message: "not allowed" }] },
          ],
        },
      });
    await check();
    expect(await screen.findByText(/1 record holds a secret/)).toBeTruthy();
    expect(publishButton()).toBeNull();
  });

  it.each([
    { duplicates: [{ fields: ["n"], ids: ["r1", "r2"] }] },
    { duplicates: null, hidden_duplicates: true },
    { hidden_duplicates: true },
  ])("never publishes duplicates: %j", async (details) => {
    await open(SECOND);
    onCheck = () => json(200, { count: 1, examples: [], ...details });
    await check();
    await screen.findByRole("alert");
    expect(publishButton()).toBeNull();
  });

  it("does not take an unreadable answer for a clean check", async () => {
    await open(SECOND);
    for (const body of [null, {}, { count: "0" }, { count: 0, examples: 1 }]) {
      onCheck = () => json(200, body);
      await check();
      await screen.findByText(/did not answer as expected/);
      expect(publishButton()).toBeNull();
    }
  });

  it("suggests signing in again when the check gets no answer", async () => {
    await open(SECOND);
    onCheck = lost;
    await check();
    await screen.findByText(/sign in again from another tab/);
    expect(draft()).toMatchObject({ text: SECOND, base: 3 });
  });

  it("keeps the draft when somebody published first", async () => {
    await open(SECOND);
    await check();
    onPublish = () => {
      server = { version: 4, text: OTHER };
      return problem(412, "Precondition Failed");
    };
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/another version was published first/);
    expect(draft()).toMatchObject({ text: SECOND, base: 3 });
    expect(
      screen.getByRole("region", { name: "Changes" }).textContent,
    ).toContain('-         "type": "string"');
    expect(button("Check").disabled).toBe(true);
    fireEvent.click(button("Replace version 4 with my draft"));
    expect(publishButton()).toBeNull();
    await check();
    onPublish = accept(SECOND);
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/Version 5 is published/);
    expect(publications().map((call) => call.ifMatch)).toEqual(['"3"', '"4"']);
  });

  it("recognizes its own publication after a lost answer", async () => {
    await open(SECOND);
    await check();
    onPublish = () => {
      server = { version: 4, text: SECOND };
      return lost();
    };
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/Version 4 is published/);
    expect(publications()).toHaveLength(1);
    expect(hasDrafts()).toBe(false);
  });

  it.each([
    ["no answer", lost],
    ["a server error", () => problem(502, "Bad Gateway")],
  ])("asks for a new check when %s published nothing", async (_, reply) => {
    await open(SECOND);
    await check();
    onPublish = reply;
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/your definition is not published/);
    expect(publishButton()).toBeNull();
    expect(draft()?.text).toBe(SECOND);
  });

  it("blocks everything until it knows what is published", async () => {
    await open(SECOND);
    await check();
    onPublish = lost;
    onRead = () => {
      throw new TypeError("Failed to fetch");
    };
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/may or may not be published/);
    expect(button("Check").disabled).toBe(true);
    expect(publishButton()).toBeNull();
    onRead = null;
    server = { version: 4, text: SECOND };
    fireEvent.click(button("Read the published version"));
    await screen.findByText(/Version 4 is published/);
  });

  it("keeps the draft and the reason after a refusal", async () => {
    await open(SECOND);
    await check();
    onPublish = () =>
      problem(409, "Incompatible records", {
        count: 1,
        examples: [{ id: "r9", errors: [] }],
      });
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/Not published: Incompatible records/);
    expect(screen.getByText("r9")).toBeTruthy();
    expect(draft()?.text).toBe(SECOND);
    expect(publishButton()).toBeNull();
  });

  it("publishes a new entity, but not over an existing one", async () => {
    await open(SECOND, "/new-entity");
    expect(
      await screen.findByText(/An entity named tasks already exists/),
    ).toBeTruthy();
    expect(button("Check").disabled).toBe(true);
    cleanup();
    server = null;
    sessionStorage.clear();
    await open(SECOND.replace("tasks", ""), "/new-entity");
    expect(screen.getByText(/The entity needs a name/)).toBeTruthy();
    await write(SECOND);
    fireEvent.click(button("Review"));
    await check();
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/Version 1 is published/);
    expect(publications()).toEqual([
      {
        method: "POST",
        path: "/_admin/v1/entities",
        body: SECOND,
        ifMatch: null,
      },
    ]);
  });

  it("refuses to change the name of an entity", async () => {
    await open(SECOND.replace("tasks", "jobs"));
    expect(screen.getByText(/The name must stay tasks/)).toBeTruthy();
    expect(button("Check").disabled).toBe(true);
  });

  it("checks against the version that the draft replaces", async () => {
    await open(SECOND);
    onCheck = () => problem(412, "Precondition Failed");
    server = { version: 4, text: OTHER };
    fireEvent.click(button("Check"));
    expect(
      await screen.findByText(/another version was published first/),
    ).toBeTruthy();
    expect(calls).toHaveLength(1);
    expect(calls[0]?.ifMatch).toBe('"3"');
    expect(readDraft("anna", "tasks")?.text).toBe(SECOND);
  });

  it("keeps a draft written after the page was left", async () => {
    const router = await open(SECOND);
    fireEvent.click(button("Check"));
    const publish = await screen.findByRole("button", { name: /^Publish/ });
    let answer: (response: Response) => void = () => {};
    onPublish = () => new Promise((resolve) => (answer = resolve));
    fireEvent.click(publish);
    await waitFor(() => expect(calls).toHaveLength(2));
    await act(() => router.navigate({ to: "/entities", ignoreBlocker: true }));
    const draft = { text: OTHER, base: 3, savedAt: new Date().toISOString() };
    writeDraft("anna", "tasks", draft);
    await act(async () => answer(accept(SECOND)() as Response));
    expect(readDraft("anna", "tasks")?.text).toBe(OTHER);
  });

  it("drops drafts older than the last sign-out", () => {
    const at = Date.now();
    const draft = { text: OTHER, base: 3, savedAt: new Date(at).toISOString() };
    writeDraft("anna", "tasks", draft);
    localStorage.setItem("entitybase-last-sign-out", String(at - 1));
    expect(readDraft("anna", "tasks")).not.toBeNull();
    localStorage.setItem("entitybase-last-sign-out", String(at));
    expect(readDraft("anna", "tasks")).toBeNull();
    localStorage.clear();
    expect(hasDrafts()).toBe(false);
  });

  it("sends no spaces and keeps large numbers", async () => {
    const text = definition(
      '"n":{"type":"integer","maximum":9007199254740995}',
    );
    onPublish = accept(text);
    await open(text.replaceAll(",", ",\n    "));
    fireEvent.click(button("Check"));
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await waitFor(() => expect(calls).toHaveLength(2));
    expect(calls.map((call) => call.body)).toEqual([text, text]);
  });

  it("warns that publishing stops the data requests", async () => {
    await open(SECOND);
    fireEvent.click(button("Check"));
    expect(await screen.findByText(/stops reads and writes/)).toBeTruthy();
  });

  it("asks again for the permission after a refusal", async () => {
    await open(SECOND);
    onCheck = () => problem(403, "Forbidden");
    const asked = () =>
      vi.mocked(fetch).mock.calls.filter(([path]) => path === "/_admin/v1/me")
        .length;
    const before = asked();
    fireEvent.click(button("Check"));
    await waitFor(() => expect(asked()).toBe(before + 1));
  });

  it("locks the text while publishing and never pulls the user back", async () => {
    const router = await open(SECOND);
    await check();
    let finish: () => void = () => undefined;
    onPublish = () =>
      new Promise((resolve) => {
        finish = () => resolve(accept(SECOND)() as Response);
      });
    fireEvent.click(await screen.findByRole("button", { name: /^Publish/ }));
    await screen.findByText(/Publishing…/);
    for (const name of ["Fields", "JSON", "Undo", "Discard changes"])
      expect(button(name).disabled).toBe(true);
    await act(() => router.navigate({ to: "/deliveries" }));
    expect(window.confirm).toHaveBeenCalledOnce();
    await act(async () => finish());
    await waitFor(() => expect(hasDrafts()).toBe(false));
    expect(router.state.location.pathname).toBe("/deliveries");
  });
});
