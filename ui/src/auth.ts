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
export const SIGNED_OUT_KEY = "entitybase-signed-out";
/** Unlike the marker above, it stays after the next sign-in. */
export const LAST_SIGN_OUT_KEY = "entitybase-last-sign-out";
let signedOutInThisTab = false;

/** The console and the dashboard can share an origin, so each has its own key. */
const signedInKey = () => `entitybase-signed-in:${window.location.pathname}`;

/** Notes that this tab had a session. It holds no token and no user name. */
function markSignedIn(signedIn: boolean): void {
  try {
    if (signedIn) window.sessionStorage.setItem(signedInKey(), "1");
    else window.sessionStorage.removeItem(signedInKey());
  } catch {
    // Without storage, a reload shows the sign-in page.
  }
}

function readSignedOutMarker(): boolean {
  try {
    return (
      signedOutInThisTab || window.localStorage.getItem(SIGNED_OUT_KEY) !== null
    );
  } catch {
    return signedOutInThisTab;
  }
}

function jwtExpiry(token: string): number | null {
  try {
    const payload = token.split(".")[1];
    if (!payload) return null;
    const base64 = payload.replace(/-/g, "+").replace(/_/g, "/");
    const claims: unknown = JSON.parse(
      atob(base64.padEnd(Math.ceil(base64.length / 4) * 4, "=")),
    );
    if (!claims || typeof claims !== "object") return null;
    const exp = (claims as Record<string, unknown>).exp;
    return typeof exp === "number" && Number.isFinite(exp) ? exp : null;
  } catch {
    return null;
  }
}

export function isSessionExpired(
  session: AuthSession,
  now = Date.now(),
): boolean {
  return session.expiresAt !== null && session.expiresAt * 1000 <= now;
}

export function getSession(): AuthSession | null {
  return currentSession;
}

export function clearSession(expected?: AuthSession): void {
  if (expected && currentSession !== expected) return;
  currentSession = null;
}

export async function signOut(queryClient: QueryClient): Promise<void> {
  signedOutInThisTab = true;
  markSignedIn(false);
  try {
    const now = String(Date.now());
    window.localStorage.setItem(LAST_SIGN_OUT_KEY, now);
    window.localStorage.setItem(SIGNED_OUT_KEY, now);
  } catch {
    // The in-memory marker still requires credentials in this tab.
  }
  await forgetSession(queryClient);
}

/** Drops the token and the loaded data without asking for credentials again. */
export async function forgetSession(queryClient: QueryClient): Promise<void> {
  clearSession();
  const canceled = queryClient.cancelQueries();
  queryClient.clear();
  await canceled;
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
  automatic = false,
): Promise<void> {
  await manager.signinRedirect({
    // A new history entry would send people forward again when they go back.
    ...(automatic ? { redirectMethod: "replace" } : {}),
    state: { route: route.startsWith("#/") ? route : "#/" },
    ...(readSignedOutMarker() ? { prompt: "login" } : {}),
  });
}

/**
 * Tells whether the page was reloaded after a sign-in: the token was only in
 * memory, so it is gone. It answers yes once, until the next successful sign-in,
 * so that a provider that fails cannot cause a loop.
 */
export function takeReloadedSession(): boolean {
  try {
    const signedIn = window.sessionStorage.getItem(signedInKey()) !== null;
    window.sessionStorage.removeItem(signedInKey());
    return signedIn && !readSignedOutMarker();
  } catch {
    return false;
  }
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
      const idTokenExpiry = user.profile.exp;
      if (
        typeof idTokenExpiry !== "number" ||
        !Number.isFinite(idTokenExpiry) ||
        idTokenExpiry <= Date.now() / 1000 - 30
      ) {
        throw new Error("Identity token is expired or has no expiration");
      }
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
        expiresAt:
          typeof user.expires_at === "number"
            ? user.expires_at
            : jwtExpiry(user.access_token),
      };
      signedOutInThisTab = false;
      markSignedIn(true);
      try {
        window.localStorage.removeItem(SIGNED_OUT_KEY);
      } catch {
        // The marker is optional when storage is unavailable.
      }
      return { returnRoute, loginError: false };
    })
    .catch(() => {
      currentSession = null;
      markSignedIn(false);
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
  signedOutInThisTab = false;
}

export function registerPageLifecycle(
  queryClient: QueryClient,
  authDisabled: boolean,
  reload: () => void = () => window.location.reload(),
): () => void {
  if (authDisabled) return () => undefined;
  const onPageHide = () => void forgetSession(queryClient);
  const onPageShow = (event: PageTransitionEvent) => {
    if (event.persisted) reload();
  };
  window.addEventListener("pagehide", onPageHide);
  window.addEventListener("pageshow", onPageShow);
  return () => {
    window.removeEventListener("pagehide", onPageHide);
    window.removeEventListener("pageshow", onPageShow);
  };
}
