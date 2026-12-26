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
import { completeCallbackOnce, resetCallbackForTests } from "./auth";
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
        profile: { name: "Admin User" },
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
  it("shows authentication disabled and the entity count", async () => {
    fetcher.mockResolvedValue(
      new Response(JSON.stringify([{ id: "one" }, { id: "two" }])),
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
          profile: { name: "Admin User" },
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
          profile: { name: "Admin User" },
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
    fetcher.mockResolvedValue(new Response(JSON.stringify([{ id: "one" }])));
    renderAt("/");
    expect(await screen.findByText("1", { selector: "p" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /Sign out/ }));
    expect(await screen.findByRole("button", { name: "Sign in" })).toBeTruthy();
    expect(screen.queryByText("1", { selector: "p" })).toBeNull();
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
