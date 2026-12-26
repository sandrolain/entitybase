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
import { HomePage, LoginErrorPage, NotFoundPage } from "./pages";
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
  const notFoundRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "$",
    component: NotFoundPage,
  });
  return rootRoute.addChildren([homeRoute, loginErrorRoute, notFoundRoute]);
}

export function createAppRouter(
  options: RouterOptions,
  history: RouterHistory = createHashHistory(),
) {
  const routeTree = createRouteTree(options);
  return createRouter({ routeTree, history });
}
