import { AlertCircle, Inbox, LoaderCircle } from "lucide-react";
import { ApiError, UnreachableError } from "./request";

export function LoadingState({ label = "Loading…" }: { label?: string }) {
  return (
    <div
      className="flex items-center gap-3 rounded-lg border bg-card p-5 text-muted-foreground"
      role="status"
    >
      <LoaderCircle
        aria-hidden="true"
        className="size-4 animate-spin text-primary motion-reduce:animate-none"
      />
      <span>{label}</span>
    </div>
  );
}

export function EmptyState({
  title,
  description,
}: {
  title: string;
  description?: string;
}) {
  return (
    <section
      className="rounded-lg border bg-card px-6 py-10 text-center"
      aria-label={title}
    >
      <Inbox
        aria-hidden="true"
        className="mx-auto mb-3 size-5 text-muted-foreground"
      />
      <h2 className="text-base font-semibold">{title}</h2>
      {description && (
        <p className="mt-1 text-sm text-muted-foreground">{description}</p>
      )}
    </section>
  );
}

export function ErrorState({
  title,
  error,
  retry,
}: {
  title: string;
  error: unknown;
  retry: () => void;
}) {
  const status = error instanceof ApiError ? error.status : null;
  const requestId = error instanceof ApiError ? error.requestId : null;
  return (
    <section
      className="rounded-lg border border-destructive/40 bg-card p-5"
      role="alert"
    >
      <div className="flex items-start gap-3">
        <AlertCircle
          aria-hidden="true"
          className="mt-0.5 size-5 shrink-0 text-destructive"
        />
        <div className="space-y-2">
          <h2 className="font-semibold">
            {title}
            {status ? ` (${status})` : ""}.
          </h2>
          {error instanceof UnreachableError && (
            <p className="text-sm text-muted-foreground">
              The server could not be reached. If you signed in through a proxy,
              that session may have expired: reload the page to sign in again.
            </p>
          )}
          {requestId && (
            <p className="text-sm text-muted-foreground">
              Request ID: {requestId}
            </p>
          )}
          <button
            type="button"
            className="rounded-md bg-primary px-3 py-2 text-sm font-medium text-primary-foreground hover:opacity-90"
            onClick={retry}
          >
            Retry
          </button>
        </div>
      </div>
    </section>
  );
}

export function CenteredCard({ children }: { children: React.ReactNode }) {
  return (
    <main className="grid min-h-svh place-items-center p-5">
      <section className="w-full max-w-md space-y-4 rounded-xl border bg-card p-7 text-card-foreground">
        {children}
      </section>
    </main>
  );
}
