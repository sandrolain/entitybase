import type { RouterHistory } from "@tanstack/react-router";
import {
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Link,
  Outlet,
} from "@tanstack/react-router";

function NotFoundPage() {
  return (
    <main>
      <h1>Page not found</h1>
      <p>The page you requested could not be found.</p>
      <Link to="/">Go to home</Link>
    </main>
  );
}

const rootRoute = createRootRoute({
  component: Outlet,
  notFoundComponent: NotFoundPage,
});

const homeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: function HomePage() {
    return (
      <main>
        <h1>Entitybase console</h1>
      </main>
    );
  },
});

const routeTree = rootRoute.addChildren([homeRoute]);

export function createAppRouter(history: RouterHistory = createHashHistory()) {
  return createRouter({ routeTree, history });
}
