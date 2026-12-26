import type { QueryClient } from "@tanstack/react-query";
import {
  InMemoryWebStorage,
  type User,
  UserManager,
  WebStorageStateStore,
} from "oidc-client-ts";
import type { AppConfig } from "./config";

export interface AuthSession {
  accessToken: string;
  displayName: string;
  expiresAt: number | null;
}

export interface AuthResult {
  returnRoute: string | null;
  loginError: boolean;
}

let currentSession: AuthSession | null = null;
let callbackPromise: Promise<AuthResult> | null = null;

export function getSession(): AuthSession | null {
  return currentSession;
}

export function clearSession(expected?: AuthSession): void {
  if (expected && currentSession !== expected) return;
  currentSession = null;
}

export async function signOut(queryClient: QueryClient): Promise<void> {
  clearSession();
  await queryClient.cancelQueries();
  queryClient.clear();
}

export function createUserManager(config: AppConfig): UserManager {
  if (config.auth_disabled) throw new Error("OIDC is disabled");
  if (
    !config.issuer ||
    !config.client_id ||
    !config.authorization_url ||
    !config.token_url
  ) {
    throw new Error("OIDC configuration is incomplete");
  }
  const extraQueryParams: Record<string, string> = {};
  if (config.audience_parameter && config.audience) {
    extraQueryParams[config.audience_parameter] = config.audience;
  }
  const pageUrl = new URL(window.location.href);
  pageUrl.search = "";
  pageUrl.hash = "";
  return new UserManager({
    authority: config.issuer,
    client_id: config.client_id,
    redirect_uri: pageUrl.toString(),
    response_type: "code",
    scope: (config.scopes ?? []).join(" "),
    metadata: {
      issuer: config.issuer,
      authorization_endpoint: config.authorization_url,
      token_endpoint: config.token_url,
    },
    userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    stateStore: new WebStorageStateStore({ store: window.sessionStorage }),
    automaticSilentRenew: false,
    monitorSession: false,
    loadUserInfo: false,
    requestTimeoutInSeconds: 15,
    extraQueryParams,
  });
}

function displayName(user: User): string {
  const profile = user.profile;
  for (const key of ["preferred_username", "name", "email", "sub"]) {
    const value = profile[key];
    if (typeof value === "string" && value.trim()) return value;
  }
  return "Admin";
}

export function safeReturnRoute(state: unknown): string | null {
  if (!state || typeof state !== "object") return null;
  const route = (state as Record<string, unknown>).route;
  return typeof route === "string" && route.startsWith("#/") ? route : null;
}

export function hasOidcCallback(url: URL): boolean {
  const params = url.searchParams;
  return params.has("code") || params.has("error");
}

// The console has no query parameters of its own, so providers may add any.
export function stripCallbackParameters(url: URL): string {
  return `${url.pathname}${url.hash}`;
}

export async function beginLogin(
  manager: UserManager,
  route: string,
): Promise<void> {
  await manager.signinRedirect({
    state: { route: route.startsWith("#/") ? route : "#/" },
  });
}

export function completeCallbackOnce(
  manager: UserManager,
  callbackUrl: string,
  config?: Pick<AppConfig, "issuer" | "client_id">,
): Promise<AuthResult> {
  if (callbackPromise) return callbackPromise;
  callbackPromise = manager
    .signinCallback(callbackUrl)
    .then((user) => {
      if (!user?.access_token)
        throw new Error("Identity provider returned no access token");
      if (config) {
        const issuer = user.profile.iss;
        const audience = user.profile.aud;
        const audiences = typeof audience === "string" ? [audience] : audience;
        if (
          issuer !== config.issuer ||
          !Array.isArray(audiences) ||
          !audiences.includes(config.client_id ?? "")
        ) {
          throw new Error("Identity token claims do not match configuration");
        }
      }
      const returnRoute = safeReturnRoute(user.state);
      currentSession = {
        accessToken: user.access_token,
        displayName: displayName(user),
        expiresAt: typeof user.expires_at === "number" ? user.expires_at : null,
      };
      return { returnRoute, loginError: false };
    })
    .catch(() => {
      currentSession = null;
      return { returnRoute: null, loginError: true };
    })
    .finally(async () => {
      try {
        await manager.removeUser();
      } catch {
        // The in-memory session remains the source of truth for this console.
      }
    });
  return callbackPromise;
}

export function resetCallbackForTests(): void {
  callbackPromise = null;
  currentSession = null;
}
