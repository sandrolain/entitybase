import type { QueryClient } from "@tanstack/react-query";
import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  type RouterHistory,
} from "@tanstack/react-router";
import type { UserManager } from "oidc-client-ts";
import type { AppConfig } from "./config";
import {
  DeliveriesPage,
  EntitiesPage,
  HomePage,
  InvalidRecordsPage,
  LoginErrorPage,
  NotFoundPage,
} from "./pages";
import { AppShell } from "./shell";

interface RouterOptions {
  config: AppConfig;
  manager: UserManager | null;
  queryClient: QueryClient;
}

function createRouteTree(options: RouterOptions) {
  const rootRoute = createRootRoute({
    component: () => <AppShell {...options} />,
  });
  const homeRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/",
    component: () => <HomePage authDisabled={options.config.auth_disabled} />,
  });
  const loginErrorRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/login-error",
    component: LoginErrorPage,
  });
  const entitiesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/entities",
    component: EntitiesPage,
  });
  const invalidRecordsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/invalid-records",
    component: InvalidRecordsPage,
  });
  const deliveriesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/deliveries",
    component: DeliveriesPage,
  });
  const notFoundRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "$",
    component: NotFoundPage,
  });
  return rootRoute.addChildren([
    homeRoute,
    entitiesRoute,
    invalidRecordsRoute,
    deliveriesRoute,
    loginErrorRoute,
    notFoundRoute,
  ]);
}

export function createAppRouter(
  options: RouterOptions,
  history: RouterHistory = createHashHistory(),
) {
  const routeTree = createRouteTree(options);
  return createRouter({ routeTree, history });
}
