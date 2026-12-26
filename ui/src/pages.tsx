import { Link, useNavigate } from "@tanstack/react-router";
import * as React from "react";
import { getSession } from "./auth";
import { EntityCount } from "./shell";
import { CenteredCard } from "./states";

export function HomePage({ authDisabled }: { authDisabled: boolean }) {
  return (
    <section className="max-w-xl space-y-4">
      <h2 className="text-sm font-medium text-muted-foreground">
        Workspace summary
      </h2>
      <EntityCount authDisabled={authDisabled} />
      <a
        className="inline-block text-xs text-muted-foreground underline-offset-4 hover:underline"
        href="./licenses.txt"
        target="_blank"
        rel="noreferrer"
      >
        Open-source licenses
      </a>
    </section>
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
