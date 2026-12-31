import type { QueryClient } from "@tanstack/react-query";
import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  type RouterHistory,
} from "@tanstack/react-router";
import type { UserManager } from "oidc-client-ts";
import type { AppConfig } from "../config";
import { EntityPage } from "./entity-page";
import { RecordPage } from "./record-page";
import { AppShell } from "./shell";
import { TrashPage } from "./trash-page";

export function createAppRouter(
  options: {
    config: AppConfig;
    manager: UserManager | null;
    queryClient: QueryClient;
  },
  history: RouterHistory = createHashHistory(),
) {
  const root = createRootRoute({ component: () => <AppShell {...options} /> });
  const home = createRoute({
    getParentRoute: () => root,
    path: "/",
    component: () => (
      <div className="space-y-2">
        <h2 className="text-xl font-semibold">Your content</h2>
        <p className="text-sm text-muted-foreground">
          Choose an entity to get started.
        </p>
      </div>
    ),
  });
  const entity = createRoute({
    getParentRoute: () => root,
    path: "/e/$entity",
    component: () => <EntityPage entity={entity.useParams().entity} />,
  });
  const record = createRoute({
    getParentRoute: () => root,
    path: "/e/$entity/$id",
    component: () => (
      <RecordPage
        entity={record.useParams().entity}
        id={record.useParams().id}
      />
    ),
  });
  const trash = createRoute({
    getParentRoute: () => root,
    path: "/e/$entity/trash",
    component: () => (
      <TrashPage
        key={trash.useParams().entity}
        entity={trash.useParams().entity}
        authDisabled={options.config.auth_disabled}
      />
    ),
  });
  const loginError = createRoute({
    getParentRoute: () => root,
    path: "/login-error",
    component: () => (
      <section className="space-y-2">
        <h2 className="text-xl font-semibold">Sign in failed</h2>
        <p className="text-sm text-muted-foreground">
          Please try signing in again.
        </p>
      </section>
    ),
  });
  const notFound = createRoute({
    getParentRoute: () => root,
    path: "$",
    component: () => (
      <section className="space-y-2">
        <h2 className="text-xl font-semibold">Page not found</h2>
        <p className="text-sm text-muted-foreground">
          That page does not exist.
        </p>
      </section>
    ),
  });
  return createRouter({
    routeTree: root.addChildren([
      home,
      entity,
      trash,
      record,
      loginError,
      notFound,
    ]),
    history,
  });
}
