import { Link, useNavigate } from "@tanstack/react-router";
import * as React from "react";
import { getSession } from "./auth";
import { EntityCount } from "./shell";

export function HomePage({ authDisabled }: { authDisabled: boolean }) {
  return (
    <section>
      <EntityCount authDisabled={authDisabled} />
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
    <main className="mx-auto max-w-xl space-y-4 p-8">
      <h1 className="text-2xl font-semibold">Sign in failed</h1>
      <p>The identity provider could not complete sign in.</p>
      <Link to="/">Try again</Link>
    </main>
  );
}

export function NotFoundPage() {
  return (
    <main className="p-8">
      <h1>Page not found</h1>
      <Link to="/">Go to home</Link>
    </main>
  );
}
