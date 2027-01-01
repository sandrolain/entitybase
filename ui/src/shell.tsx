import {
  type QueryClient,
  type UseQueryResult,
  useQuery,
} from "@tanstack/react-query";
import {
  Link,
  Outlet,
  useNavigate,
  useRouterState,
} from "@tanstack/react-router";
import { Activity, Boxes, CircleAlert, LogOut, Menu, Send } from "lucide-react";
import type { UserManager } from "oidc-client-ts";
import * as React from "react";
import {
  apiGetEntities,
  isEntityName,
  queryRetry,
  queryRetryDelay,
} from "./api";
import {
  type AuthSession,
  beginLogin,
  clearSession,
  forgetSession,
  getSession,
  SIGNED_OUT_KEY,
  signOut,
} from "./auth";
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
} from "./components/beui/animated-sidebar";
import type { AppConfig } from "./config";
import { clearDrafts, hasDrafts } from "./drafts";
import { Logo } from "./logo";
import { CenteredCard, ErrorState, LoadingState } from "./states";
import { ThemeToggle } from "./theme-toggle";

interface ShellProps {
  config: AppConfig;
  manager: UserManager | null;
  queryClient: QueryClient;
}

const navigation = [
  { title: "Overview", href: "#/", path: "/", icon: Activity },
  { title: "Entities", href: "#/entities", path: "/entities", icon: Boxes },
  {
    title: "Invalid records",
    href: "#/invalid-records",
    path: "/invalid-records",
    icon: CircleAlert,
  },
  {
    title: "Deliveries",
    href: "#/deliveries",
    path: "/deliveries",
    icon: Send,
  },
] as const;

export function EntityCount({ authDisabled }: { authDisabled: boolean }) {
  const query = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({ fetcher: fetch, authDisabled, signal }),
  });
  if (query.isPending) return <LoadingState label="Loading entities…" />;
  if (query.error) return null;
  return (
    <Link
      to="/entities"
      className="group block rounded-lg border bg-card p-5 transition-colors hover:border-primary focus-visible:ring-2 focus-visible:ring-ring"
    >
      <p className="text-sm font-medium text-muted-foreground">Entities</p>
      <p className="mt-2 text-3xl font-semibold tabular-nums text-card-foreground">
        {query.data.length}
      </p>
      <span className="mt-3 inline-block text-sm font-medium text-primary">
        View entities <span aria-hidden="true">→</span>
      </span>
    </Link>
  );
}

function AuthAction({
  children,
  onClick,
}: {
  children: string;
  onClick: () => void;
}) {
  return (
    <button
      className="inline-flex items-center justify-center rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground hover:opacity-90 focus-visible:ring-2 focus-visible:ring-ring"
      onClick={onClick}
      type="button"
    >
      {children}
    </button>
  );
}

function SignedInConsole({
  config,
  session,
  signOutUser,
  entities,
}: {
  config: AppConfig;
  session: AuthSession | null;
  signOutUser: () => void;
  entities: UseQueryResult<unknown[], unknown>;
}) {
  const pathname = useRouterState({
    select: (state) => state.location.pathname,
  });
  const navigate = useNavigate();
  const [, entityName, edit] =
    /^\/entities\/([^/]+)(\/edit)?$/.exec(pathname) ?? [];
  const entityTitle =
    entityName && isEntityName(entityName)
      ? `${edit ? "Edit " : ""}${entityName}`
      : null;
  const titleRef = React.useRef<HTMLHeadingElement>(null);
  const pageTitle =
    entityTitle ??
    navigation.find((item) => item.path === pathname)?.title ??
    (pathname === "/new-entity" ? "New entity" : null) ??
    "Page not found";
  React.useEffect(() => {
    if (pathname) titleRef.current?.focus();
  }, [pathname]);

  return (
    <AnimatedSidebarProvider>
      {/* A button, because a #main-content link would change the route. */}
      <button
        type="button"
        onClick={() => document.getElementById("main-content")?.focus()}
        className="sr-only z-[60] rounded-md bg-card px-4 py-2 text-primary focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:ring-2 focus:ring-ring"
      >
        Skip to content
      </button>
      <AnimatedSidebar
        collapsible="icon"
        ariaLabel="Main navigation"
        className="shadow-none"
        panelClassName="bg-card"
      >
        <AnimatedSidebarHeader>
          <div className="flex h-10 items-center gap-3 px-2 text-sm font-semibold text-card-foreground">
            <Logo className="size-7 shrink-0" />
            <span className="truncate group-data-[state=collapsed]/sidebar:hidden">
              Entitybase
            </span>
          </div>
        </AnimatedSidebarHeader>
        <AnimatedSidebarContent>
          <AnimatedSidebarMenu aria-label="Pages">
            {navigation.map(({ title, href, path, icon: Icon }) => (
              <AnimatedSidebarMenuItem key={path}>
                <AnimatedSidebarMenuButton
                  href={href}
                  icon={<Icon className="size-4" />}
                  onSelect={(event) => {
                    if (event.metaKey || event.ctrlKey || event.shiftKey)
                      return;
                    // Following the link would bypass the router, which could
                    // not ask before leaving unpublished changes.
                    event.preventDefault();
                    void navigate({ to: path });
                  }}
                  isActive={
                    pathname === path ||
                    (path === "/entities" &&
                      (pathname.startsWith("/entities/") ||
                        pathname === "/new-entity"))
                  }
                >
                  {title}
                </AnimatedSidebarMenuButton>
              </AnimatedSidebarMenuItem>
            ))}
          </AnimatedSidebarMenu>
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
              title="Signing out removes this console session. Your identity provider session stays open."
              aria-label="Sign out. Signing out removes this console session. Your identity provider session stays open."
              onClick={signOutUser}
              className="flex min-h-9 items-center gap-2 rounded-md px-2 text-sm font-medium text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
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
        {config.auth_disabled && (
          <div
            role="status"
            className="border-b bg-muted px-5 py-2 text-sm text-muted-foreground"
          >
            Authentication is disabled
          </div>
        )}
        <header className="sticky top-0 z-30 flex h-16 items-center gap-3 border-b bg-background px-4 md:px-6">
          <AnimatedSidebarTrigger
            aria-label="Toggle navigation menu"
            className="rounded-md border bg-card text-card-foreground"
          >
            <Menu aria-hidden="true" className="size-4" />
          </AnimatedSidebarTrigger>
          <h1
            ref={titleRef}
            tabIndex={-1}
            className="min-w-0 flex-1 truncate text-lg font-semibold outline-none"
          >
            {pageTitle}
          </h1>
          <ThemeToggle />
        </header>
        <main
          id="main-content"
          tabIndex={-1}
          className="w-full max-w-6xl flex-1 space-y-5 p-5 outline-none md:p-8"
        >
          {/* Keep an open page, and what is typed in it, if a refresh fails. */}
          {entities.error && !entities.data ? (
            <ErrorState
              title="Could not load entities"
              error={entities.error}
              retry={() => void entities.refetch()}
            />
          ) : entities.isPending ? (
            <LoadingState label="Loading console…" />
          ) : (
            <Outlet />
          )}
        </main>
      </div>
    </AnimatedSidebarProvider>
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
  const [accessDenied, setAccessDenied] = React.useState(false);
  React.useEffect(() => {
    if (config.auth_disabled) return;
    const clearConsole = (reason: "expired" | "denied" | "signed-out") => {
      void forgetSession(queryClient);
      if (reason === "signed-out") clearDrafts();
      setSession(null);
      setExpired(reason === "expired");
      setAccessDenied(reason === "denied");
    };
    const handleExpired = () => clearConsole("expired");
    const handleDenied = () => clearConsole("denied");
    const handleStorage = (event: StorageEvent) => {
      if (event.key === SIGNED_OUT_KEY && event.newValue !== null)
        clearConsole("signed-out");
    };
    window.addEventListener("admin-session-expired", handleExpired);
    window.addEventListener("admin-access-denied", handleDenied);
    window.addEventListener("storage", handleStorage);
    return () => {
      window.removeEventListener("admin-session-expired", handleExpired);
      window.removeEventListener("admin-access-denied", handleDenied);
      window.removeEventListener("storage", handleStorage);
    };
  }, [config.auth_disabled, queryClient]);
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
      timer = setTimeout(
        expire,
        Math.max(0, Math.min(expiresAt * 1000 - Date.now(), maxDelay)),
      );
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
    if (
      hasDrafts() &&
      !window.confirm("Sign out? Your unpublished drafts will be deleted.")
    )
      return;
    clearDrafts();
    void signOut(queryClient);
    setSession(null);
    setExpired(false);
    setAccessDenied(false);
  };

  if (isLoginError) return <Outlet />;
  if (!window.isSecureContext && !config.auth_disabled)
    return (
      <CenteredCard>
        <h1 className="text-xl font-semibold">Secure context required</h1>
        <p className="text-sm text-muted-foreground">
          Open the console over HTTPS or localhost.
        </p>
      </CenteredCard>
    );
  if (!config.auth_disabled && expired)
    return (
      <CenteredCard>
        <h1 className="text-xl font-semibold">Session expired</h1>
        <AuthAction onClick={() => void startLogin()}>Sign in</AuthAction>
        {loginMessage && (
          <p role="alert" className="text-sm text-destructive">
            {loginMessage}
          </p>
        )}
      </CenteredCard>
    );
  if (!config.auth_disabled && accessDenied)
    return (
      <CenteredCard>
        <h1 className="text-xl font-semibold">Access denied</h1>
        <p className="text-sm text-muted-foreground">
          Your account cannot access the admin console.
        </p>
        <AuthAction onClick={handleSignOut}>Sign out</AuthAction>
      </CenteredCard>
    );
  if (!config.auth_disabled && !session)
    return (
      <CenteredCard>
        <Logo className="size-12" />
        <h1 className="text-xl font-semibold">Entitybase console</h1>
        <p className="text-sm text-muted-foreground">
          Sign in to inspect your entities.
        </p>
        <AuthAction onClick={() => void startLogin()}>Sign in</AuthAction>
        {loginMessage && (
          <p role="alert" className="text-sm text-destructive">
            {loginMessage}
          </p>
        )}
      </CenteredCard>
    );
  return (
    <SignedInConsole
      config={config}
      session={session}
      signOutUser={handleSignOut}
      entities={entities}
    />
  );
}
