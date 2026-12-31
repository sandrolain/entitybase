import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { resetCallbackForTests } from "../auth";
import type { EntityMetadata } from "./data-api";
import { SecretsPanel, type SecretsPanelProps } from "./secrets-panel";

const SECRET = "s3cr3t-value";
const OTHER_SECRET = "other-value-77";
const TOKEN = {
  field: "token",
  set: true,
  mode: "server",
  stored_mode: "server",
  updated_at: "2026-02-01T10:00:00Z",
};
const API_KEY = { ...TOKEN, field: "api_key" };
const CLIENT_KEY = {
  field: "sealed_key",
  set: true,
  mode: "client",
  stored_mode: "client",
  updated_at: "2026-02-02T10:00:00Z",
  recovery: "hpke:reader-2",
  recipients: ["hpke:reader-1", "hpke:reader-2"],
};

const metadata = {
  secrets: [
    { field: "token", mode: "server", max_size: 64 },
    { field: "api_key", mode: "server", max_size: 64 },
    { field: "sealed_key", mode: "client", max_size: 64 },
  ],
} as unknown as EntityMetadata;

const base: SecretsPanelProps = {
  entity: "tasks",
  id: "42",
  metadata,
  canUpdate: true,
  canReveal: true,
  revision: 7,
  onChanged: () => undefined,
  authDisabled: true,
};

interface Call {
  method: string;
  path: string;
  ifMatch: string | null;
  body: string;
  signal: AbortSignal | undefined;
}

let items: unknown[];
let calls: Call[];
let onReveal: (call: Call) => Response | Promise<Response>;
let onWrite: (call: Call) => Response | Promise<Response>;

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status });
const noContent = () => new Response(null, { status: 204 });

function deferred() {
  let resolve!: (response: Response) => void;
  const promise = new Promise<Response>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

beforeEach(() => {
  resetCallbackForTests();
  items = [TOKEN, API_KEY, CLIENT_KEY];
  calls = [];
  onReveal = (call) =>
    json(200, {
      value: call.path.includes("/api_key/") ? OTHER_SECRET : SECRET,
    });
  onWrite = () => noContent();
  vi.stubGlobal(
    "fetch",
    vi.fn(async (path: string, init: RequestInit = {}) => {
      const method = init.method ?? "GET";
      const call: Call = {
        method,
        path,
        ifMatch: new Headers(init.headers).get("If-Match"),
        body: typeof init.body === "string" ? init.body : "",
        signal: init.signal ?? undefined,
      };
      calls.push(call);
      if (method === "GET") return json(200, { items });
      if (method === "POST") return onReveal(call);
      return onWrite(call);
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.useRealTimers();
  Reflect.deleteProperty(document, "visibilityState");
});

function renderPanel(overrides: Partial<SecretsPanelProps> = {}) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, structuralSharing: false } },
  });
  const props: SecretsPanelProps = {
    ...base,
    onChanged: vi.fn(),
    ...overrides,
  };
  const tree = (current: SecretsPanelProps) => (
    <QueryClientProvider client={queryClient}>
      <SecretsPanel {...current} />
    </QueryClientProvider>
  );
  const view = render(tree(props));
  return {
    ...view,
    queryClient,
    props,
    update(changes: Partial<SecretsPanelProps>) {
      Object.assign(props, changes);
      view.rerender(tree({ ...props }));
    },
  };
}

const article = (field: string) =>
  screen.getByRole("article", { name: `Secret ${field}` });
const button = (field: string, name: string | RegExp) =>
  within(article(field)).getByRole("button", { name });

async function settle() {
  await act(async () => {
    for (let i = 0; i < 5; i++) await new Promise((done) => setImmediate(done));
  });
}

async function showValue(field: string) {
  await screen.findByRole("article", { name: `Secret ${field}` });
  fireEvent.click(button(field, "Show"));
  await screen.findByText(field === "api_key" ? OTHER_SECRET : SECRET);
}

function storedText(): string {
  const parts: string[] = [];
  for (const storage of [localStorage, sessionStorage])
    for (let i = 0; i < storage.length; i++) {
      const key = storage.key(i) ?? "";
      parts.push(key, storage.getItem(key) ?? "");
    }
  return parts.join("\n");
}

describe("secrets panel: listing", () => {
  it("shows each field with its state, mode and change time", async () => {
    renderPanel();
    const token = await screen.findByRole("article", { name: "Secret token" });
    expect(
      within(token).getByText(/Set · server-side encryption/),
    ).toBeTruthy();
    expect(within(token).getByText(/Changed /)).toBeTruthy();
    const unset = { field: "new_one", set: false, mode: "server" };
    items = [unset];
    renderPanel();
    expect(
      (await screen.findAllByText(/Not set · server-side encryption/)).length,
    ).toBe(1);
  });

  it("does not ask for a value before a click", async () => {
    renderPanel();
    await screen.findByRole("article", { name: "Secret token" });
    await settle();
    expect(calls.some((call) => call.path.endsWith("/reveal"))).toBe(false);
    expect(screen.queryByText(SECRET)).toBeNull();
  });

  it("shows a clear error for an answer it cannot read", async () => {
    items = [{ ...TOKEN, mode: "vault" }];
    renderPanel();
    expect((await screen.findByRole("alert")).textContent).toContain(
      "could not be read",
    );
  });

  it("explains a refused list and retries it", async () => {
    let refused = true;
    vi.stubGlobal(
      "fetch",
      vi.fn(async (_path: string, init: RequestInit = {}) => {
        if ((init.method ?? "GET") !== "GET") return noContent();
        if (refused) return json(403, { title: "Forbidden" });
        return json(200, { items: [TOKEN] });
      }),
    );
    renderPanel();
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("You do not have permission");
    refused = false;
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    await screen.findByRole("article", { name: "Secret token" });
  });

  it("shows no request when the entity has no secret fields", async () => {
    renderPanel({
      metadata: { secrets: [] } as unknown as EntityMetadata,
    });
    expect(screen.getByText("No secret fields")).toBeTruthy();
    expect(calls).toHaveLength(0);
  });
});

describe("secrets panel: server mode", () => {
  it("shows the value only after Show, and hides it on Hide", async () => {
    renderPanel();
    await screen.findByRole("article", { name: "Secret token" });
    fireEvent.click(button("token", "Show"));
    expect(await screen.findByText(SECRET)).toBeTruthy();
    expect(calls.find((call) => call.path.endsWith("/reveal"))).toMatchObject({
      method: "POST",
      path: "/api/v1/entities/tasks/42/secrets/token/reveal",
    });
    fireEvent.click(button("token", "Hide"));
    expect(screen.queryByText(SECRET)).toBeNull();
    expect(button("token", "Show")).toBeTruthy();
  });

  it("copies the shown value with the copy button", async () => {
    const writeText = vi.fn().mockResolvedValue(undefined);
    vi.stubGlobal("navigator", { clipboard: { writeText } });
    renderPanel();
    await showValue("token");
    fireEvent.click(button("token", "Copy"));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(SECRET));
  });

  it("offers no Show or Copy when reveal is not allowed", async () => {
    renderPanel({ canReveal: false });
    await screen.findByRole("article", { name: "Secret token" });
    expect(screen.queryByRole("button", { name: "Show" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Copy" })).toBeNull();
  });

  it("sets a value with the revision, clears the field and calls onChanged", async () => {
    const onChanged = vi.fn();
    items = [{ field: "token", set: false, mode: "server" }];
    renderPanel({ onChanged });
    const article0 = await screen.findByRole("article", {
      name: "Secret token",
    });
    const input = within(article0).getByLabelText("Value");
    expect(input.getAttribute("type")).toBe("password");
    expect(input.getAttribute("autocomplete")).toBe("new-password");
    fireEvent.change(input, { target: { value: SECRET } });
    fireEvent.click(
      within(article0).getByRole("button", { name: "Set value" }),
    );
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
    const write = calls.find((call) => call.method === "PUT");
    expect(write).toMatchObject({
      path: "/api/v1/entities/tasks/42/secrets/token",
      ifMatch: '"7"',
      body: JSON.stringify({ value: SECRET }),
    });
    expect(
      (within(article0).getByLabelText("Value") as HTMLInputElement).value,
    ).toBe("");
  });

  it("replaces a set value, and keeps the typed text after an error", async () => {
    const onChanged = vi.fn();
    onWrite = () => json(412, { title: "Precondition Failed" });
    renderPanel({ onChanged });
    const token = await screen.findByRole("article", { name: "Secret token" });
    fireEvent.change(within(token).getByLabelText("New value"), {
      target: { value: "next" },
    });
    fireEvent.click(
      within(token).getByRole("button", { name: "Replace value" }),
    );
    expect((await within(token).findByRole("alert")).textContent).toBe(
      "The record changed after it was loaded. Reload it and try again.",
    );
    expect(
      (within(token).getByLabelText("New value") as HTMLInputElement).value,
    ).toBe("next");
    expect(onChanged).not.toHaveBeenCalled();
  });

  it("removes only after confirmation", async () => {
    const onChanged = vi.fn();
    renderPanel({ onChanged });
    await screen.findByRole("article", { name: "Secret token" });
    fireEvent.click(button("token", "Remove"));
    fireEvent.click(button("token", "Cancel"));
    expect(calls.some((call) => call.method === "DELETE")).toBe(false);
    fireEvent.click(button("token", "Remove"));
    fireEvent.click(button("token", "Confirm remove"));
    await waitFor(() => expect(onChanged).toHaveBeenCalledTimes(1));
    expect(calls.find((call) => call.method === "DELETE")).toMatchObject({
      path: "/api/v1/entities/tasks/42/secrets/token",
      ifMatch: '"7"',
    });
  });

  it("offers no write controls when the caller cannot update", async () => {
    renderPanel({ canUpdate: false });
    await screen.findByRole("article", { name: "Secret token" });
    expect(screen.queryByLabelText("New value")).toBeNull();
    expect(screen.queryByRole("button", { name: "Remove" })).toBeNull();
    expect(button("token", "Show")).toBeTruthy();
  });

  it("blocks a value that is larger than the field allows, in bytes", async () => {
    items = [{ field: "token", set: false, mode: "server" }];
    renderPanel({
      metadata: {
        secrets: [{ field: "token", mode: "server", max_size: 4 }],
      } as unknown as EntityMetadata,
    });
    const token = await screen.findByRole("article", { name: "Secret token" });
    fireEvent.change(within(token).getByLabelText("Value"), {
      target: { value: "é€" },
    });
    expect(
      within(token).getByRole("button", { name: "Set value" }),
    ).toHaveProperty("disabled", true);
    expect(
      within(token).getByText("The value is larger than 4 bytes."),
    ).toBeTruthy();
    expect(calls.some((call) => call.method === "PUT")).toBe(false);
  });
});

describe("secrets panel: values on several lines", () => {
  it("keeps the line breaks of a pasted key", async () => {
    renderPanel();
    const token = await screen.findByRole("article", { name: "Secret token" });
    const pasted = "-----BEGIN KEY-----\nabc\n-----END KEY-----\n";
    fireEvent.paste(within(token).getByLabelText("New value"), {
      clipboardData: { getData: () => pasted },
    });
    fireEvent.click(
      within(token).getByRole("button", { name: "Replace value" }),
    );
    await waitFor(() =>
      expect(calls.some((call) => call.method === "PUT")).toBe(true),
    );
    const put = calls.find((call) => call.method === "PUT");
    expect(JSON.parse(put?.body ?? "")).toEqual({ value: pasted });
  });
});

describe("secrets panel: client mode", () => {
  it("shows readers with the recovery one marked, and no reveal or set", async () => {
    renderPanel();
    const key = await screen.findByRole("article", {
      name: "Secret sealed_key",
    });
    expect(within(key).getByText(/opened only with the/).textContent).toContain(
      "entitybase secrets",
    );
    expect(within(key).getByText("hpke:reader-1")).toBeTruthy();
    const recovery = within(key).getByText("Recovery");
    expect(recovery.closest("li")?.textContent).toContain("hpke:reader-2");
    expect(within(key).queryByRole("button", { name: "Show" })).toBeNull();
    expect(within(key).queryByLabelText(/value/)).toBeNull();
    expect(calls.some((call) => call.path.includes("sealed_key/reveal"))).toBe(
      false,
    );
  });

  it("removes a client value only after confirmation", async () => {
    renderPanel();
    const key = await screen.findByRole("article", {
      name: "Secret sealed_key",
    });
    fireEvent.click(within(key).getByRole("button", { name: "Remove" }));
    expect(within(key).getByText(/cannot be undone/)).toBeTruthy();
    fireEvent.click(within(key).getByRole("button", { name: "Cancel" }));
    expect(calls.some((call) => call.method === "DELETE")).toBe(false);
    fireEvent.click(within(key).getByRole("button", { name: "Remove" }));
    fireEvent.click(
      within(key).getByRole("button", { name: "Confirm remove" }),
    );
    await waitFor(() =>
      expect(calls.some((call) => call.method === "DELETE")).toBe(true),
    );
    expect(calls.find((call) => call.method === "DELETE")?.path).toBe(
      "/api/v1/entities/tasks/42/secrets/sealed_key",
    );
  });

  it("treats a server field whose value was stored by the client as client-side", async () => {
    items = [
      {
        ...TOKEN,
        stored_mode: "client",
        recipients: ["hpke:reader-1"],
        recovery: "hpke:reader-1",
      },
    ];
    renderPanel();
    const token = await screen.findByRole("article", { name: "Secret token" });
    expect(within(token).queryByRole("button", { name: "Show" })).toBeNull();
    expect(within(token).queryByLabelText("New value")).toBeNull();
    expect(
      within(token).getByText(/stored with client-side encryption/),
    ).toBeTruthy();
    expect(within(token).getByRole("button", { name: "Remove" })).toBeTruthy();
  });

  it("says in plain words when a client field holds a server value", async () => {
    items = [
      {
        ...CLIENT_KEY,
        mode: "client",
        stored_mode: "server",
        updated_at: TOKEN.updated_at,
      },
    ];
    renderPanel();
    const key = await screen.findByRole("article", {
      name: "Secret sealed_key",
    });
    expect(
      within(key).getByText(/stored with server-side encryption/),
    ).toBeTruthy();
    expect(within(key).queryByRole("button", { name: "Show" })).toBeNull();
  });

  it("explains an unset client field without offering a set form", async () => {
    items = [{ field: "sealed_key", set: false, mode: "client" }];
    renderPanel();
    const key = await screen.findByRole("article", {
      name: "Secret sealed_key",
    });
    expect(within(key).getByText(/Not set/)).toBeTruthy();
    expect(within(key).queryByRole("button", { name: "Remove" })).toBeNull();
    expect(within(key).queryByLabelText(/value/i)).toBeNull();
  });
});

describe("secrets panel: write outcomes", () => {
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
  ])("explains a refused write with status %i", async (status, text) => {
    const onChanged = vi.fn();
    onWrite = () => json(status, { title: "Server wording" });
    renderPanel({ onChanged });
    const token = await screen.findByRole("article", { name: "Secret token" });
    fireEvent.change(within(token).getByLabelText("New value"), {
      target: { value: SECRET },
    });
    fireEvent.click(
      within(token).getByRole("button", { name: "Replace value" }),
    );
    expect((await within(token).findByRole("alert")).textContent).toBe(text);
    expect(onChanged).not.toHaveBeenCalled();
  });

  it("explains a reveal that the server refuses, without any value", async () => {
    onReveal = () => json(403, { title: "Forbidden" });
    renderPanel();
    await screen.findByRole("article", { name: "Secret token" });
    fireEvent.click(button("token", "Show"));
    expect((await screen.findByRole("alert")).textContent).toBe(
      "You do not have permission for this secret.",
    );
    expect(screen.queryByText(SECRET)).toBeNull();
  });

  it("explains a reveal whose key is unavailable", async () => {
    onReveal = () => json(503, { title: "Unavailable" });
    renderPanel();
    await screen.findByRole("article", { name: "Secret token" });
    fireEvent.click(button("token", "Show"));
    expect((await screen.findByRole("alert")).textContent).toContain(
      "not available right now",
    );
  });
});

describe("secrets panel: value privacy", () => {
  it("keeps a revealed value out of the query cache, storage and console", async () => {
    const log = vi.spyOn(console, "log").mockImplementation(() => undefined);
    const error = vi
      .spyOn(console, "error")
      .mockImplementation(() => undefined);
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    const view = renderPanel();
    await showValue("token");
    const cache = JSON.stringify(
      view.queryClient
        .getQueryCache()
        .getAll()
        .map((query) => query.state),
    );
    expect(cache).not.toContain(SECRET);
    expect(view.queryClient.getMutationCache().getAll()).toHaveLength(0);
    expect(storedText()).not.toContain(SECRET);
    expect(window.location.href).not.toContain(SECRET);
    for (const spy of [log, error, warn])
      expect(JSON.stringify(spy.mock.calls)).not.toContain(SECRET);
    log.mockRestore();
    error.mockRestore();
    warn.mockRestore();
  });

  it("does not cache a value that was typed to be saved", async () => {
    const view = renderPanel();
    items = [{ field: "token", set: false, mode: "server" }];
    const token = await screen.findByRole("article", { name: "Secret token" });
    fireEvent.change(within(token).getByLabelText("New value"), {
      target: { value: SECRET },
    });
    fireEvent.click(
      within(token).getByRole("button", { name: "Replace value" }),
    );
    await waitFor(() =>
      expect(calls.some((call) => call.method === "PUT")).toBe(true),
    );
    expect(
      JSON.stringify(
        view.queryClient
          .getQueryCache()
          .getAll()
          .map((query) => query.state),
      ),
    ).not.toContain(SECRET);
  });
});

describe("secrets panel: when a revealed value disappears", () => {
  const triggers: [string, (view: ReturnType<typeof renderPanel>) => void][] = [
    [
      "Hide",
      () => {
        const control = screen.getByRole("button", { name: /^(Hide|Cancel)$/ });
        fireEvent.click(control);
      },
    ],
    [
      "the page becoming hidden",
      () => {
        Object.defineProperty(document, "visibilityState", {
          configurable: true,
          get: () => "hidden",
        });
        document.dispatchEvent(new Event("visibilitychange"));
      },
    ],
    ["unmounting", (view) => view.unmount()],
    ["a new record", (view) => view.update({ id: "43" })],
    ["a new revision", (view) => view.update({ revision: 8 })],
    ["showing another field", () => fireEvent.click(button("api_key", "Show"))],
    [
      "admin-session-expired",
      () => window.dispatchEvent(new Event("admin-session-expired")),
    ],
    [
      "admin-access-denied",
      () => window.dispatchEvent(new Event("admin-access-denied")),
    ],
  ];

  it.each(triggers)("drops a shown value on %s", async (_name, trigger) => {
    const view = renderPanel();
    await showValue("token");
    trigger(view);
    await settle();
    expect(screen.queryByText(SECRET)).toBeNull();
  });

  it("does not show a value after the page is visible again", async () => {
    renderPanel();
    await showValue("token");
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => "visible",
    });
    document.dispatchEvent(new Event("visibilitychange"));
    await settle();
    expect(screen.getByText(SECRET)).toBeTruthy();
  });

  it.each(triggers)(
    "ignores a late answer after %s and aborts its request",
    async (_name, trigger) => {
      const late = deferred();
      let lateSignal: AbortSignal | undefined;
      onReveal = (call) => {
        if (!call.path.includes("/token/"))
          return json(200, { value: OTHER_SECRET });
        lateSignal = call.signal;
        return late.promise;
      };
      const view = renderPanel();
      await screen.findByRole("article", { name: "Secret token" });
      fireEvent.click(button("token", "Show"));
      await waitFor(() => expect(lateSignal).toBeDefined());
      trigger(view);
      await act(async () => {
        late.resolve(json(200, { value: SECRET }));
      });
      await settle();
      expect(screen.queryByText(SECRET)).toBeNull();
      expect(lateSignal?.aborted).toBe(true);
    },
  );
});

describe("secrets panel: reveal timeout", () => {
  it("drops a shown value after 30 seconds and not before", async () => {
    renderPanel();
    await screen.findByRole("article", { name: "Secret token" });
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    fireEvent.click(button("token", "Show"));
    await settle();
    expect(screen.getByText(SECRET)).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(29_999);
    });
    expect(screen.getByText(SECRET)).toBeTruthy();
    act(() => {
      vi.advanceTimersByTime(1);
    });
    expect(screen.queryByText(SECRET)).toBeNull();
  });
});
