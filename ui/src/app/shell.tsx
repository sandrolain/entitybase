import { type QueryClient, useQuery } from "@tanstack/react-query";
import { Link, Outlet, useRouterState } from "@tanstack/react-router";
import { LogOut, Menu } from "lucide-react";
import type { UserManager } from "oidc-client-ts";
import * as React from "react";
import {
  type AuthSession,
  beginLogin,
  clearSession,
  forgetSession,
  getSession,
  SIGNED_OUT_KEY,
  signOut,
} from "../auth";
import {
  AnimatedSidebar,
  AnimatedSidebarContent,
  AnimatedSidebarFooter,
  AnimatedSidebarHeader,
  AnimatedSidebarMenu,
  AnimatedSidebarMenuButton,
  AnimatedSidebarMenuItem,
  AnimatedSidebarProvider,
  AnimatedSidebarTrigger,
} from "../components/beui/animated-sidebar";
import type { AppConfig } from "../config";
import { Logo } from "../logo";
import { CenteredCard, EmptyState, ErrorState, LoadingState } from "../states";
import { ThemeToggle } from "../theme-toggle";
import { getEntities } from "./data-api";

/** One or two letters that tell the entities apart when the menu is collapsed. */
export function initials(label: string): string {
  return label
    .split(/[^\p{L}\p{N}]+/u)
    .filter(Boolean)
    .slice(0, 2)
    .map((word) => (Array.from(word)[0] ?? "").toUpperCase())
    .join("");
}

export function AppShell({
  config,
  manager,
  queryClient,
}: {
  config: AppConfig;
  manager: UserManager | null;
  queryClient: QueryClient;
}) {
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  });
  const [session, setSession] = React.useState<AuthSession | null>(
    getSession(),
  );
  const [expired, setExpired] = React.useState(false);
  const [denied, setDenied] = React.useState(false);
  const [loginMessage, setLoginMessage] = React.useState("");
  const entities = useQuery({
    queryKey: ["app", "entities"],
    queryFn: ({ signal }) =>
      getEntities({ signal, authDisabled: config.auth_disabled }),
    enabled: config.auth_disabled || Boolean(session),
  });
  React.useEffect(() => {
    if (config.auth_disabled) return;
    const clear = (reason: "expired" | "denied" | "signed-out") => {
      void forgetSession(queryClient);
      setSession(null);
      setExpired(reason === "expired");
      setDenied(reason === "denied");
    };
    const onExpired = () => clear("expired");
    const onDenied = () => clear("denied");
    const onStorage = (event: StorageEvent) => {
      if (event.key === SIGNED_OUT_KEY && event.newValue !== null)
        clear("signed-out");
    };
    window.addEventListener("admin-session-expired", onExpired);
    window.addEventListener("admin-access-denied", onDenied);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener("admin-session-expired", onExpired);
      window.removeEventListener("admin-access-denied", onDenied);
      window.removeEventListener("storage", onStorage);
    };
  }, [config.auth_disabled, queryClient]);
  React.useEffect(() => {
    const expiresAt = session?.expiresAt;
    if (
      !session ||
      expiresAt === null ||
      expiresAt === undefined ||
      config.auth_disabled
    )
      return;
    const expire = () => {
      if (getSession() !== session) return;
      if (Date.now() >= expiresAt * 1000) {
        clearSession(session);
        setSession(null);
        setExpired(true);
        void queryClient.cancelQueries().then(() => queryClient.clear());
      }
    };
    const timer = setTimeout(
      expire,
      Math.max(0, expiresAt * 1000 - Date.now()),
    );
    document.addEventListener("visibilitychange", expire);
    return () => {
      clearTimeout(timer);
      document.removeEventListener("visibilitychange", expire);
    };
  }, [config.auth_disabled, queryClient, session]);
  const login = async () => {
    if (!manager) return;
    setLoginMessage("");
    try {
      await beginLogin(manager, window.location.hash);
    } catch {
      setLoginMessage("Could not start sign in. Please try again.");
    }
  };
  const logout = () => {
    void signOut(queryClient);
    setSession(null);
    setExpired(false);
    setDenied(false);
  };
  const loginError = pathname === "/login-error";
  if (loginError)
    return (
      <CenteredCard>
        <h1 className="text-xl font-semibold">Sign in failed</h1>
        <p className="text-sm text-muted-foreground">Please try again.</p>
        <button
          type="button"
          className="rounded-md bg-primary px-4 py-2 text-sm text-primary-foreground"
          onClick={() => void login()}
        >
          Sign in
        </button>
      </CenteredCard>
    );
  if (!config.auth_disabled && (expired || denied || !session))
    return (
      <CenteredCard>
        <Logo className="size-12" />
        <h1 className="text-xl font-semibold">
          {expired
            ? "Session expired"
            : denied
              ? "Access denied"
              : "Entitybase"}
        </h1>
        <p className="text-sm text-muted-foreground">
          {denied
            ? "Your account cannot access this dashboard."
            : "Sign in to view your content."}
        </p>
        <button
          type="button"
          className="rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground focus-visible:ring-2 focus-visible:ring-ring"
          onClick={denied ? logout : () => void login()}
        >
          {denied ? "Sign out" : "Sign in"}
        </button>
        {loginMessage && (
          <p role="alert" className="text-sm text-destructive">
            {loginMessage}
          </p>
        )}
      </CenteredCard>
    );
  const entityLabel = (segment: string) => {
    let name = segment;
    try {
      name = decodeURIComponent(segment);
    } catch {
      // Not a name from a link of this page: show it as it is.
    }
    return entities.data?.find((item) => item.name === name)?.label || name;
  };
  const title =
    pathname === "/"
      ? "Your content"
      : pathname.startsWith("/e/")
        ? entityLabel(pathname.split("/")[2] ?? "")
        : "Page not found";
  return (
    <AnimatedSidebarProvider>
      <button
        type="button"
        onClick={() => document.getElementById("main-content")?.focus()}
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[60] focus:rounded-md focus:bg-card focus:p-3 focus:ring-2 focus:ring-ring"
      >
        Skip to content
      </button>
      <AnimatedSidebar
        collapsible="icon"
        ariaLabel="Entity navigation"
        className="shadow-none"
        panelClassName="bg-card"
      >
        <AnimatedSidebarHeader>
          <Link
            to="/"
            aria-label="Entitybase"
            className="flex h-10 items-center gap-3 px-2 text-sm font-semibold text-card-foreground"
          >
            <Logo className="size-7 shrink-0" />
            <span className="truncate group-data-[state=collapsed]/sidebar:hidden">
              Entitybase
            </span>
          </Link>
        </AnimatedSidebarHeader>
        <AnimatedSidebarContent>
          <AnimatedSidebarMenu aria-label="Entities">
            {entities.data?.map((entity) => (
              <AnimatedSidebarMenuItem key={entity.name}>
                <AnimatedSidebarMenuButton
                  href={`#/e/${encodeURIComponent(entity.name)}`}
                  icon={
                    <span className="grid size-5 place-items-center rounded bg-primary/15 text-[0.625rem] font-semibold leading-none text-foreground">
                      {initials(entity.label || entity.name)}
                    </span>
                  }
                  isActive={
                    pathname === `/e/${entity.name}` ||
                    pathname.startsWith(`/e/${entity.name}/`)
                  }
                >
                  {entity.label || entity.name}
                </AnimatedSidebarMenuButton>
              </AnimatedSidebarMenuItem>
            ))}
          </AnimatedSidebarMenu>
          {entities.data?.length === 0 && (
            <p className="px-3 py-2 text-sm text-muted-foreground">
              No entities available
            </p>
          )}
        </AnimatedSidebarContent>
        <AnimatedSidebarFooter>
          {session && (
            <p
              className="truncate px-2 text-xs text-muted-foreground group-data-[state=collapsed]/sidebar:hidden"
              title={session.displayName}
            >
              {session.displayName}
            </p>
          )}
          {!config.auth_disabled && (
            <button
              type="button"
              aria-label="Sign out"
              title="Sign out"
              onClick={logout}
              className="flex min-h-9 items-center gap-2 rounded-md px-2 text-sm font-medium text-muted-foreground hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring"
            >
              <LogOut aria-hidden="true" className="size-4 shrink-0" />
              <span className="truncate group-data-[state=collapsed]/sidebar:hidden">
                Sign out
              </span>
            </button>
          )}
        </AnimatedSidebarFooter>
      </AnimatedSidebar>
      <div className="flex min-h-svh min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex h-16 items-center gap-3 border-b bg-background px-4 md:px-6">
          <AnimatedSidebarTrigger
            aria-label="Toggle navigation menu"
            className="rounded-md border bg-card text-card-foreground"
          >
            <Menu aria-hidden="true" className="size-4" />
          </AnimatedSidebarTrigger>
          <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">
            {title}
          </h1>
          <ThemeToggle />
        </header>
        <main
          id="main-content"
          tabIndex={-1}
          className="w-full max-w-6xl flex-1 space-y-5 p-5 outline-none md:p-8"
        >
          {entities.isPending ? (
            <LoadingState label="Loading entities…" />
          ) : entities.error ? (
            <ErrorState
              title="Could not load entities"
              error={entities.error}
              retry={() => void entities.refetch()}
            />
          ) : entities.data?.length === 0 && pathname === "/" ? (
            <EmptyState
              title="No entities available"
              description="There are no entities available to your account."
            />
          ) : (
            <Outlet />
          )}
        </main>
      </div>
    </AnimatedSidebarProvider>
  );
}
