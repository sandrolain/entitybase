import { type QueryClient, useQuery } from "@tanstack/react-query";
import { Outlet, useRouterState } from "@tanstack/react-router";
import type { UserManager } from "oidc-client-ts";
import * as React from "react";
import { ApiError, apiGetEntities, queryRetry, queryRetryDelay } from "./api";
import {
  type AuthSession,
  beginLogin,
  clearSession,
  getSession,
  signOut,
} from "./auth";
import type { AppConfig } from "./config";

interface ShellProps {
  config: AppConfig;
  manager: UserManager | null;
  queryClient: QueryClient;
}

export function EntityCount({ authDisabled }: { authDisabled: boolean }) {
  const query = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({ fetcher: fetch, authDisabled, signal }),
  });
  if (query.isPending) return <p>Loading entities…</p>;
  if (query.error) return null;
  return <p>Entities: {query.data.length}</p>;
}

function ReadError({ error, retry }: { error: unknown; retry: () => void }) {
  const status = error instanceof ApiError ? ` (${error.status})` : "";
  const requestId = error instanceof ApiError ? error.requestId : null;
  return (
    <div className="space-y-2" role="alert">
      <p>Could not load entities{status}.</p>
      {requestId && <p>Request ID: {requestId}</p>}
      <button
        className="rounded border px-3 py-1"
        onClick={retry}
        type="button"
      >
        Retry
      </button>
    </div>
  );
}

function ActionButton({
  children,
  onClick,
}: {
  children: string;
  onClick: () => void;
}) {
  return (
    <button
      className="rounded bg-slate-900 px-4 py-2 text-white"
      onClick={onClick}
      type="button"
    >
      {children}
    </button>
  );
}

export function AppShell({ config, manager, queryClient }: ShellProps) {
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  });
  const [session, setSession] = React.useState<AuthSession | null>(
    getSession(),
  );
  const [expired, setExpired] = React.useState(false);
  const [loginMessage, setLoginMessage] = React.useState("");
  const isLoginError = pathname === "/login-error";
  const entities = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({
        fetcher: fetch,
        authDisabled: config.auth_disabled,
        signal,
      }),
    enabled: config.auth_disabled || Boolean(session),
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });

  React.useEffect(() => {
    const handleExpired = () => {
      void queryClient.cancelQueries();
      queryClient.clear();
      setSession(null);
      setExpired(true);
    };
    window.addEventListener("admin-session-expired", handleExpired);
    return () =>
      window.removeEventListener("admin-session-expired", handleExpired);
  }, [queryClient]);

  React.useEffect(() => {
    const expiresAt = session?.expiresAt;
    if (
      !session ||
      expiresAt === null ||
      expiresAt === undefined ||
      config.auth_disabled
    )
      return;
    const maxDelay = 2 ** 31 - 1;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let active = true;
    const expire = () => {
      if (!active || getSession() !== session) return;
      if (Date.now() < expiresAt * 1000) {
        schedule();
        return;
      }
      clearSession(session);
      setSession(null);
      setExpired(true);
      void queryClient.cancelQueries().then(() => queryClient.clear());
    };
    const schedule = () => {
      if (timer !== undefined) clearTimeout(timer);
      const remaining = expiresAt * 1000 - Date.now();
      timer = setTimeout(expire, Math.max(0, Math.min(remaining, maxDelay)));
    };
    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") expire();
    };
    schedule();
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      active = false;
      if (timer !== undefined) clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [config.auth_disabled, queryClient, session]);

  const startLogin = async () => {
    if (!manager) return;
    setLoginMessage("");
    try {
      await beginLogin(manager, window.location.hash);
    } catch {
      setLoginMessage("Could not start sign in. Please try again.");
    }
  };
  const handleSignOut = () => {
    void signOut(queryClient);
    setSession(null);
    setExpired(false);
  };

  if (isLoginError) return <Outlet />;
  if (!window.isSecureContext && !config.auth_disabled) {
    return (
      <main className="mx-auto max-w-xl space-y-3 p-8">
        <h1 className="text-2xl font-semibold">Secure context required</h1>
        <p>Open the console over HTTPS or localhost.</p>
      </main>
    );
  }
  if (!config.auth_disabled && expired) {
    return (
      <main className="mx-auto max-w-xl space-y-4 p-8">
        <h1 className="text-2xl font-semibold">Session expired</h1>
        <ActionButton onClick={() => void startLogin()}>Sign in</ActionButton>
        {loginMessage && <p role="alert">{loginMessage}</p>}
      </main>
    );
  }
  if (!config.auth_disabled && !session) {
    return (
      <main className="mx-auto max-w-xl space-y-4 p-8">
        <h1 className="text-2xl font-semibold">Entitybase console</h1>
        <ActionButton onClick={() => void startLogin()}>Sign in</ActionButton>
        {loginMessage && <p role="alert">{loginMessage}</p>}
      </main>
    );
  }
  if (
    !config.auth_disabled &&
    entities.error instanceof ApiError &&
    entities.error.status === 403
  ) {
    return (
      <main className="mx-auto max-w-xl space-y-4 p-8">
        <h1 className="text-2xl font-semibold">Access denied</h1>
        <p>Your account cannot access the admin console.</p>
        <ActionButton onClick={handleSignOut}>Sign out</ActionButton>
      </main>
    );
  }
  return (
    <main className="mx-auto max-w-3xl space-y-5 p-8">
      {config.auth_disabled && (
        <p className="rounded bg-amber-100 p-3">Authentication is disabled</p>
      )}
      <header className="flex items-center justify-between">
        <div>
          <h1 className="text-2xl font-semibold">Entitybase console</h1>
          {session && <p>{session.displayName}</p>}
        </div>
        {!config.auth_disabled && (
          <ActionButton onClick={handleSignOut}>Sign out</ActionButton>
        )}
      </header>
      {!config.auth_disabled && (
        <p>
          Signing out removes this console session. Your identity provider
          session stays open.
        </p>
      )}
      {entities.error ? (
        <ReadError
          error={entities.error}
          retry={() => void entities.refetch()}
        />
      ) : (
        <Outlet />
      )}
    </main>
  );
}
