import { QueryClient } from "@tanstack/react-query";
import { OidcClient } from "oidc-client-ts";
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  beginLogin,
  completeCallbackOnce,
  createUserManager,
  getSession,
  hasOidcCallback,
  registerPageLifecycle,
  resetCallbackForTests,
  safeReturnRoute,
  signOut,
  stripCallbackParameters,
  takeReloadedSession,
} from "./auth";
import { loadConfig, validateConfig } from "./config";

const config = validateConfig({
  auth_disabled: false,
  issuer: "https://id.example.test",
  client_id: "console",
  authorization_url: "https://id.example.test/authorize",
  token_url: "https://id.example.test/token",
  scopes: ["openid", "profile"],
  audience: "admin-api",
  audience_parameter: "resource",
});

const encode = (value: object) =>
  btoa(JSON.stringify(value))
    .replace(/=/g, "")
    .replace(/\+/g, "-")
    .replace(/\//g, "_");
const jwt = (claims: object) => `${encode({ alg: "none" })}.${encode(claims)}.`;

beforeEach(() => {
  resetCallbackForTests();
  localStorage.clear();
  sessionStorage.clear();
  window.history.replaceState(null, "", "/ui/?keep=yes#/entities");
});

async function prepareLogin() {
  const manager = createUserManager(config);
  const client = new OidcClient(manager.settings);
  const request = await client.createSigninRequest({
    state: { route: "#/entities" },
    request_type: "si:r",
  });
  const authorizeUrl = new URL(request.url);
  const state = authorizeUrl.searchParams.get("state");
  if (!state) throw new Error("OIDC state was not generated");
  const nonce = authorizeUrl.searchParams.get("nonce");
  const fetcher = vi.fn(
    async (input: RequestInfo | URL, _init?: RequestInit) => {
      const url = String(input);
      if (url !== config.token_url)
        throw new Error(`Unexpected request to ${url}`);
      return new Response(
        JSON.stringify({
          access_token: "test-access-token",
          token_type: "Bearer",
          expires_in: 3600,
          id_token: jwt({
            iss: config.issuer,
            sub: "admin-subject",
            aud: config.client_id,
            exp: Math.floor(Date.now() / 1000) + 3600,
            iat: Math.floor(Date.now() / 1000),
            nonce,
            preferred_username: "admin",
          }),
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    },
  );
  vi.stubGlobal("fetch", fetcher);
  return { manager, authorizeUrl, state, fetcher };
}

describe("OIDC authentication", () => {
  it("uses PKCE and audience, exchanges the code, and keeps tokens out of storage and URL", async () => {
    const { manager, authorizeUrl, state, fetcher } = await prepareLogin();
    expect(authorizeUrl.searchParams.get("code_challenge_method")).toBe("S256");
    expect(authorizeUrl.searchParams.get("resource")).toBe("admin-api");
    expect(
      hasOidcCallback(
        new URL(`https://console.test/ui/?state=${state}&code=abc`),
      ),
    ).toBe(true);
    const callback = new URL(
      `https://console.test/ui/?state=${state}&code=abc#/entities`,
    );
    window.history.replaceState(null, "", stripCallbackParameters(callback));
    const result = await completeCallbackOnce(
      manager,
      callback.toString(),
      config,
    );
    expect(result.loginError).toBe(false);
    expect("session" in result).toBe(false);
    expect(getSession()?.displayName).toBe("admin");
    expect(getSession()?.accessToken).toBe("test-access-token");
    expect(getSession()?.expiresAt).toBeGreaterThan(
      Math.floor(Date.now() / 1000),
    );
    const call = fetcher.mock.calls[0];
    if (!call) throw new Error("Token endpoint was not called");
    const [url, init] = call;
    const body = new URLSearchParams(String(init?.body));
    expect(String(url)).toBe(config.token_url);
    expect(body.get("code_verifier")).toBeTruthy();
    expect(body.get("redirect_uri")).toBe(manager.settings.redirect_uri);
    expect(localStorage.length).toBe(0);
    // Only the note that this tab had a session.
    expect({ ...sessionStorage }).toEqual({ "entitybase-signed-in:/ui/": "1" });
    expect(window.location.href).not.toContain("test-access-token");
    expect(window.location.href).not.toContain("abc");
  });

  it("rejects unknown state without calling fetch and rejects a reused state", async () => {
    const { manager, state, fetcher } = await prepareLogin();
    const bad = await manager
      .signinCallback(`https://console.test/ui/?state=unknown&code=abc`)
      .catch((error) => error);
    expect(bad).toBeInstanceOf(Error);
    expect(fetcher).not.toHaveBeenCalled();
    resetCallbackForTests();
    const callback = `https://console.test/ui/?state=${state}&code=abc`;
    await completeCallbackOnce(manager, callback);
    expect(fetcher).toHaveBeenCalledTimes(1);
    resetCallbackForTests();
    const reused = await manager
      .signinCallback(callback)
      .catch((error) => error);
    expect(reused).toBeInstanceOf(Error);
    expect(fetcher).toHaveBeenCalledTimes(1);
  });

  it("reports an identity provider error", async () => {
    const { manager, state, fetcher } = await prepareLogin();
    const callback = `https://console.test/ui/?state=${state}&error=access_denied&error_description=Denied`;
    const result = await completeCallbackOnce(manager, callback);
    expect(result.loginError).toBe(true);
    expect(fetcher).not.toHaveBeenCalled();
  });

  it("rejects an ID token with an issuer or audience that does not match config", async () => {
    const manager = {
      signinCallback: vi.fn().mockResolvedValue({
        access_token: "token",
        state: {},
        profile: {
          iss: "https://wrong.test",
          aud: [config.client_id],
          sub: "x",
        },
      }),
      removeUser: vi.fn(),
    } as unknown as import("oidc-client-ts").UserManager;
    const result = await completeCallbackOnce(manager, "", config);
    expect(result.loginError).toBe(true);
    expect(getSession()).toBeNull();
  });

  it("requires state on callback URLs and applies a 15 second token request timeout", () => {
    expect(hasOidcCallback(new URL("https://console.test/ui/?code=abc"))).toBe(
      true,
    );
    expect(
      hasOidcCallback(new URL("https://console.test/ui/?error=denied")),
    ).toBe(true);
    expect(createUserManager(config).settings.requestTimeoutInSeconds).toBe(15);
  });

  it("loads configuration without using the HTTP cache", async () => {
    const fetcher = vi
      .fn()
      .mockResolvedValue(
        new Response(JSON.stringify({ auth_disabled: true }), { status: 200 }),
      );
    await expect(loadConfig(fetcher)).resolves.toEqual({ auth_disabled: true });
    expect(fetcher).toHaveBeenCalledWith(
      "./config.json",
      expect.objectContaining({
        cache: "no-store",
        credentials: "same-origin",
        redirect: "error",
      }),
    );
  });

  it("ignores unsafe return routes and recognizes callback parameters", () => {
    expect(safeReturnRoute({ route: "https://evil.test" })).toBeNull();
    expect(safeReturnRoute({ route: "#/entities" })).toBe("#/entities");
    const callback = new URL(
      "https://console.test/ui/?state=s&error=access_denied&iss=https%3A%2F%2Fid.test&scope=openid",
    );
    expect(hasOidcCallback(callback)).toBe(true);
    expect(stripCallbackParameters(callback)).toBe("/ui/");
  });

  it("configures code flow and validates disabled authentication config", () => {
    const manager = createUserManager(config);
    expect(manager.settings.response_type).toBe("code");
    expect(manager.settings.automaticSilentRenew).toBe(false);
    expect(manager.settings.monitorSession).toBe(false);
    expect(manager.settings.loadUserInfo).toBe(false);
    expect(manager.settings.extraQueryParams).toEqual({
      resource: "admin-api",
    });
    expect(manager.settings.redirect_uri).toBe("http://localhost:3000/ui/");
    expect(validateConfig({ auth_disabled: true, writes: true })).toEqual({
      auth_disabled: true,
      writes: true,
    });
    expect(validateConfig({ auth_disabled: true, writes: "yes" })).toEqual({
      auth_disabled: true,
    });
    expect(validateConfig({ auth_disabled: true })).toEqual({
      auth_disabled: true,
    });
  });

  it("sign out clears a live token and query cache", async () => {
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "real-test-token",
          state: {},
          profile: { sub: "admin", exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
        removeUser: vi.fn(),
      } as unknown as import("oidc-client-ts").UserManager,
      "",
    );
    expect(getSession()?.accessToken).toBe("real-test-token");
    const queryClient = new QueryClient();
    queryClient.setQueryData(["sensitive"], "admin-data");
    await signOut(queryClient);
    expect(getSession()).toBeNull();
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
    expect(localStorage.getItem("entitybase-signed-out")).toMatch(/^\d+$/);
  });

  it("requests credentials after sign out and removes the marker after login", async () => {
    const manager = { signinRedirect: vi.fn().mockResolvedValue(undefined) };
    localStorage.setItem("entitybase-signed-out", "123");
    await beginLogin(manager as never, "#/");
    const request = await new OidcClient(
      createUserManager(config).settings,
    ).createSigninRequest(manager.signinRedirect.mock.calls[0]?.[0]);
    const params = new URL(request.url).searchParams;
    expect(params.get("prompt")).toBe("login");
    expect(params.get("resource")).toBe("admin-api");
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "token",
          state: {},
          profile: { sub: "admin", exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
        removeUser: vi.fn(),
      } as never,
      "",
    );
    expect(localStorage.getItem("entitybase-signed-out")).toBeNull();
  });

  it("does not add prompt=login after session expiry", async () => {
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "expired-access-token",
          expires_at: Math.floor(Date.now() / 1000) - 1,
          profile: { exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
      } as never,
      "",
    );
    const manager = { signinRedirect: vi.fn().mockResolvedValue(undefined) };
    await beginLogin(manager as never, "#/");
    expect(manager.signinRedirect).toHaveBeenCalledWith({
      state: { route: "#/" },
    });
    expect(localStorage.getItem("entitybase-signed-out")).toBeNull();
  });

  describe("after a reload", () => {
    const signIn = (signinCallback: () => Promise<unknown>) => {
      resetCallbackForTests();
      return completeCallbackOnce(
        { signinCallback, removeUser: vi.fn() } as never,
        "",
      );
    };
    const accepted = async () => ({
      access_token: "secret-token",
      state: {},
      profile: { sub: "admin", exp: Math.floor(Date.now() / 1000) + 3600 },
    });

    it("signs in again once, and stores no token", async () => {
      expect(takeReloadedSession()).toBe(false);
      await signIn(accepted);
      expect(JSON.stringify({ ...sessionStorage })).toBe(
        '{"entitybase-signed-in:/ui/":"1"}',
      );
      expect(takeReloadedSession()).toBe(true);
      expect(takeReloadedSession()).toBe(false);
    });

    it("adds no history entry when it signs in on its own", async () => {
      const manager = { signinRedirect: vi.fn().mockResolvedValue(undefined) };
      await beginLogin(manager as never, "#/entities", true);
      expect(manager.signinRedirect).toHaveBeenCalledWith({
        state: { route: "#/entities" },
        redirectMethod: "replace",
      });
    });

    it("waits for the user after a failure or a sign-out", async () => {
      await signIn(accepted);
      await signIn(() => Promise.reject(new Error("login_required")));
      expect(takeReloadedSession()).toBe(false);

      await signIn(accepted);
      await signOut(new QueryClient());
      expect(takeReloadedSession()).toBe(false);

      // Another tab signed out.
      await signIn(accepted);
      localStorage.setItem("entitybase-signed-out", "1");
      expect(takeReloadedSession()).toBe(false);
    });

    it("keeps the console and the dashboard apart", async () => {
      await signIn(accepted);
      window.history.replaceState(null, "", "/app/#/");
      expect(takeReloadedSession()).toBe(false);
    });
  });

  it("rejects callbacks with a missing or expired ID token expiration", async () => {
    for (const profile of [
      { sub: "admin" },
      { sub: "admin", exp: Math.floor(Date.now() / 1000) - 60 },
    ]) {
      resetCallbackForTests();
      const result = await completeCallbackOnce(
        {
          signinCallback: vi.fn().mockResolvedValue({
            access_token: "token",
            profile,
          }),
          removeUser: vi.fn(),
        } as never,
        "",
      );
      expect(result.loginError).toBe(true);
      expect(getSession()).toBeNull();
    }
  });

  it("accepts an ID token within the clock tolerance", async () => {
    for (const offset of [10, -10]) {
      resetCallbackForTests();
      const result = await completeCallbackOnce(
        {
          signinCallback: vi.fn().mockResolvedValue({
            access_token: "token",
            profile: { exp: Math.floor(Date.now() / 1000) + offset },
          }),
          removeUser: vi.fn(),
        } as never,
        "",
      );
      expect(result.loginError).toBe(false);
    }
  });

  it("uses access token exp when expires_in is omitted and tolerates opaque tokens", async () => {
    const expiry = Math.floor(Date.now() / 1000) + 120;
    const payload = btoa(JSON.stringify({ exp: expiry }))
      .replace(/=/g, "")
      .replace(/\+/g, "-")
      .replace(/\//g, "_");
    for (const accessToken of [`header.${payload}.sig`, "opaque-token"]) {
      resetCallbackForTests();
      await completeCallbackOnce(
        {
          signinCallback: vi.fn().mockResolvedValue({
            access_token: accessToken,
            profile: { exp: expiry },
          }),
          removeUser: vi.fn(),
        } as never,
        "",
      );
      expect(getSession()?.expiresAt).toBe(
        accessToken === "opaque-token" ? null : expiry,
      );
    }
  });

  it("clears session and query data on pagehide, and reloads persisted pageshow", async () => {
    await completeCallbackOnce(
      {
        signinCallback: vi.fn().mockResolvedValue({
          access_token: "token",
          profile: { exp: Math.floor(Date.now() / 1000) + 3600 },
        }),
      } as never,
      "",
    );
    const queryClient = new QueryClient();
    queryClient.setQueryData(["sensitive"], "private");
    const reload = vi.fn();
    registerPageLifecycle(queryClient, false, reload);
    window.dispatchEvent(new Event("pagehide"));
    expect(getSession()).toBeNull();
    expect(queryClient.getQueryCache().getAll()).toHaveLength(0);
    window.dispatchEvent(
      new PageTransitionEvent("pageshow", { persisted: true }),
    );
    expect(reload).toHaveBeenCalledOnce();
    const disabledReload = vi.fn();
    registerPageLifecycle(queryClient, true, disabledReload);
    window.dispatchEvent(
      new PageTransitionEvent("pageshow", { persisted: true }),
    );
    expect(disabledReload).not.toHaveBeenCalled();
  });
});
