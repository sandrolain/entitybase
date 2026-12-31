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
import {
  type EntityListSearch,
  EntityPage,
  sanitizeEntitySearch,
} from "./entity-page";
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
    validateSearch: sanitizeEntitySearch,
    component: () => {
      const currentSearch = entity.useSearch();
      const navigate = entity.useNavigate();
      const name = entity.useParams().entity;
      return (
        <EntityPage
          key={name}
          entity={name}
          searchParams={currentSearch}
          updateSearch={(next: EntityListSearch) =>
            void navigate({ search: next })
          }
          authDisabled={options.config.auth_disabled}
        />
      );
    },
  });
  const record = createRoute({
    getParentRoute: () => root,
    path: "/e/$entity/$id",
    component: () => (
      <RecordPage
        key={`${record.useParams().entity}/${record.useParams().id}`}
        entity={record.useParams().entity}
        id={record.useParams().id}
        authDisabled={options.config.auth_disabled}
      />
    ),
  });
  const newRecord = createRoute({
    getParentRoute: () => root,
    path: "/e/$entity/new",
    component: () => (
      <RecordPage
        key={newRecord.useParams().entity}
        entity={newRecord.useParams().entity}
        authDisabled={options.config.auth_disabled}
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
      newRecord,
      trash,
      record,
      loginError,
      notFound,
    ]),
    history,
  });
}
