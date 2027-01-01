import { QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import {
  beginLogin,
  completeCallbackOnce,
  createUserManager,
  hasOidcCallback,
  registerPageLifecycle,
  stripCallbackParameters,
  takeReloadedSession,
} from "./auth";
import { loadConfig } from "./config";
import { createQueryClient } from "./query-client";
import { createAppRouter } from "./router";
import { initializeTheme } from "./theme";
import "./styles.css";

initializeTheme();
const rootElement = document.getElementById("root");
if (!rootElement) throw new Error("Root element was not found");
const root = createRoot(rootElement);

async function start() {
  const callbackUrl = new URL(window.location.href);
  const isCallback = hasOidcCallback(callbackUrl);
  if (isCallback) {
    window.history.replaceState(null, "", stripCallbackParameters(callbackUrl));
  }

  try {
    const config = await loadConfig();
    const manager = config.auth_disabled ? null : createUserManager(config);
    const queryClient = createQueryClient();
    // Before any redirect, so that coming back with the browser reloads the page.
    registerPageLifecycle(queryClient, config.auth_disabled);
    if (manager && !isCallback && takeReloadedSession()) {
      root.render(<main className="mx-auto max-w-xl p-8">Signing in…</main>);
      try {
        await beginLogin(manager, window.location.hash, true);
        return;
      } catch {
        // The page below offers the sign-in button.
      }
    }
    if (isCallback && manager) {
      root.render(<main className="mx-auto max-w-xl p-8">Signing in…</main>);
      const hasState = callbackUrl.searchParams.has("state");
      const result = hasState
        ? await completeCallbackOnce(manager, callbackUrl.toString(), config)
        : { loginError: true, returnRoute: null };
      if (result.loginError) {
        window.history.replaceState(
          null,
          "",
          `${window.location.pathname}${window.location.search}#/login-error`,
        );
      } else if (result.returnRoute) {
        window.history.replaceState(null, "", result.returnRoute);
      }
    }
    const router = createAppRouter({ config, manager, queryClient });
    root.render(
      <StrictMode>
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      </StrictMode>,
    );
  } catch {
    root.render(
      <main className="mx-auto max-w-xl space-y-3 p-8">
        <h1 className="text-2xl font-semibold">Console unavailable</h1>
        <p>
          Configuration could not be loaded. Reload the page: if you signed in
          through a proxy, that session may have expired.
        </p>
      </main>,
    );
  }
}

void start();
