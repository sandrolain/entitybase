import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { queryRetry, queryRetryDelay } from "./api";
import {
  completeCallbackOnce,
  createUserManager,
  hasOidcCallback,
  stripCallbackParameters,
} from "./auth";
import { loadConfig } from "./config";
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
        window.location.hash = result.returnRoute;
      }
    }
    const queryClient = new QueryClient({
      defaultOptions: {
        queries: { retry: queryRetry, retryDelay: queryRetryDelay },
      },
    });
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
        <p>Configuration could not be loaded.</p>
      </main>,
    );
  }
}

void start();
