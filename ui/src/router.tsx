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
import { DeliveriesPage } from "./deliveries";
import { EntitiesPage } from "./entities";
import { EntityDetailPage } from "./entity-detail";
import { EntityEditorPage } from "./entity-editor";
import { InvalidRecordsPage } from "./invalid-records";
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
  const entitiesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/entities",
    component: () => <EntitiesPage config={options.config} />,
  });
  const entityDetailRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/entities/$name",
    validateSearch: (search: Record<string, unknown>) => ({
      version:
        typeof search.version === "number" &&
        Number.isInteger(search.version) &&
        search.version > 0
          ? search.version
          : typeof search.version === "string" &&
              /^[1-9]\d*$/.test(search.version)
            ? Number(search.version)
            : undefined,
    }),
    component: () => <EntityDetailPage config={options.config} />,
  });
  const entityEditRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/entities/$name/edit",
    validateSearch: (search: Record<string, unknown>) => ({
      view: search.view === "review" ? "review" : undefined,
    }),
    component: () => (
      <EntityEditorPage
        config={options.config}
        name={entityEditRoute.useParams().name}
        initialView={entityEditRoute.useSearch().view}
      />
    ),
  });
  // Outside /entities/, where "new" is a valid entity name.
  const newEntityRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/new-entity",
    component: () => <EntityEditorPage config={options.config} />,
  });
  const invalidRecordsRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/invalid-records",
    validateSearch: (search: Record<string, unknown>) => ({
      entity: typeof search.entity === "string" ? search.entity : undefined,
    }),
    component: () => (
      <InvalidRecordsPage authDisabled={options.config.auth_disabled} />
    ),
  });
  const deliveriesRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "/deliveries",
    validateSearch: (search: Record<string, unknown>) => ({
      status: typeof search.status === "string" ? search.status : undefined,
    }),
    component: () => (
      <DeliveriesPage authDisabled={options.config.auth_disabled} />
    ),
  });
  const notFoundRoute = createRoute({
    getParentRoute: () => rootRoute,
    path: "$",
    component: NotFoundPage,
  });
  return rootRoute.addChildren([
    homeRoute,
    entitiesRoute,
    entityDetailRoute,
    entityEditRoute,
    newEntityRoute,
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
