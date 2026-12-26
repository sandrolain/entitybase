import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import * as React from "react";
import { getSession } from "./auth";
import { EntityCount } from "./shell";
import { CenteredCard, EmptyState } from "./states";

export function HomePage({ authDisabled }: { authDisabled: boolean }) {
  return (
    <section className="max-w-xl space-y-4">
      <h2 className="text-sm font-medium text-muted-foreground">
        Workspace summary
      </h2>
      <EntityCount authDisabled={authDisabled} />
    </section>
  );
}

export function InvalidRecordsPage() {
  const search = useSearch({ from: "/invalid-records" });
  return (
    <EmptyState
      title="Coming next"
      description={
        search.entity
          ? `Records for ${search.entity} that do not match the current definition will appear here.`
          : "Records that do not match the current definition will appear here."
      }
    />
  );
}

export function DeliveriesPage() {
  return (
    <EmptyState
      title="Coming next"
      description="Webhook deliveries will appear here."
    />
  );
}

export function LoginErrorPage() {
  const navigate = useNavigate();
  React.useEffect(() => {
    if (getSession()) void navigate({ to: "/", replace: true });
  }, [navigate]);
  if (getSession()) return null;
  return (
    <CenteredCard>
      <h1 className="text-xl font-semibold">Sign in failed</h1>
      <p className="text-sm text-muted-foreground">
        The identity provider could not complete sign in.
      </p>
      <Link
        className="inline-flex rounded-md bg-primary px-4 py-2 text-sm font-medium text-primary-foreground"
        to="/"
      >
        Try again
      </Link>
    </CenteredCard>
  );
}

export function NotFoundPage() {
  return (
    <section className="max-w-xl space-y-3 rounded-lg border bg-card p-6">
      <p className="text-sm text-muted-foreground">
        The page you requested does not exist.
      </p>
      <Link
        className="inline-flex text-sm font-medium text-primary underline-offset-4 hover:underline"
        to="/"
      >
        Go to overview
      </Link>
    </section>
  );
}
