import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import type { UserManager } from "oidc-client-ts";
import { afterEach, describe, expect, it, vi } from "vitest";
import { completeCallbackOnce, resetCallbackForTests } from "../auth";
import { createAppRouter } from "./router";
import { initials } from "./shell";

const config = {
  auth_disabled: false,
  issuer: "https://id.test",
  client_id: "app",
  authorization_url: "https://id.test/auth",
  token_url: "https://id.test/token",
  scopes: ["openid"],
  audience_parameter: "" as const,
};
const authDisabledConfig = { auth_disabled: true };
const manager = {
  signinRedirect: vi.fn().mockResolvedValue(undefined),
} as unknown as UserManager;
function renderAt(
  path: string,
  queryClient: QueryClient,
  authDisabled = false,
) {
  const router = createAppRouter(
    {
      config: authDisabled ? authDisabledConfig : config,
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
  return router;
}
async function setSession() {
  resetCallbackForTests();
  await completeCallbackOnce(
    {
      signinCallback: vi.fn().mockResolvedValue({
        access_token: "token",
        state: {},
        profile: {
          sub: "user@example.test",
          exp: Math.floor(Date.now() / 1000) + 3600,
        },
      }),
      removeUser: vi.fn(),
    } as unknown as UserManager,
    "",
  );
}

afterEach(() => {
  cleanup();
  resetCallbackForTests();
  vi.unstubAllGlobals();
});

describe("dashboard shell", () => {
  it("routes home, entity, record, login error, and unknown paths", async () => {
    const queryClient = new QueryClient();
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response('{"items":[]}')),
    );
    const router = renderAt("/", queryClient, true);
    await waitFor(() => expect(router.state.location.pathname).toBe("/"));
    await router.navigate({
      to: "/e/$entity",
      params: { entity: "customers" },
    });
    expect(router.state.location.pathname).toBe("/e/customers");
    await router.navigate({
      to: "/e/$entity/$id",
      params: { entity: "customers", id: "42" },
    });
    expect(router.state.location.pathname).toBe("/e/customers/42");
    await router.navigate({ to: "/login-error" });
    expect(router.state.location.pathname).toBe("/login-error");
    await router.navigate({ to: "/missing" });
    expect(router.state.matches.at(-1)?.routeId).toBe("/$");
  });

  it("marks each entity in the menu with its initials", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(
          JSON.stringify({
            items: [
              { name: "shopping_items", label: null, operations: ["read"] },
              { name: "customers", label: "Clienti", operations: ["read"] },
            ],
          }),
        ),
      ),
    );
    renderAt("/", new QueryClient(), true);
    // The initials are hidden from screen readers, which read the name.
    const link = await screen.findByRole("link", { name: "shopping_items" });
    expect(link.textContent).toContain("SI");
    expect(screen.getByRole("link", { name: "Clienti" }).textContent).toContain(
      "C",
    );
    expect(initials("Ordini dell'anno 2027")).toBe("OD");
    expect(initials("écoles-été")).toBe("ÉÉ");
    expect(initials("…")).toBe("");
  });

  it("shows the empty list state for an account with no available entities", async () => {
    const queryClient = new QueryClient();
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response('{"items":[]}')),
    );
    renderAt("/", queryClient, true);
    expect(
      await screen.findByText(
        "There are no entities available to your account.",
      ),
    ).toBeTruthy();
  });

  it("shows a lost session after a 401 response", async () => {
    await setSession();
    const queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    queryClient.setQueryData(["sensitive"], "private");
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response("{}", { status: 401 })),
    );
    renderAt("/", queryClient);
    expect(await screen.findByText("Session expired")).toBeTruthy();
    expect(queryClient.getQueryData(["sensitive"])).toBeUndefined();
  });

  it("sign out clears cached dashboard data", async () => {
    await setSession();
    const queryClient = new QueryClient();
    queryClient.setQueryData(["sensitive"], "private");
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(new Response('{"items":[]}')),
    );
    renderAt("/", queryClient);
    const button = await screen.findByRole("button", { name: "Sign out" });
    fireEvent.click(button);
    await waitFor(() =>
      expect(queryClient.getQueryData(["sensitive"])).toBeUndefined(),
    );
    expect(
      await screen.findByText("Sign in to view your content."),
    ).toBeTruthy();
  });
});
