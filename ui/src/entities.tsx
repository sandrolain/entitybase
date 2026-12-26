import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { apiGetEntities, queryRetry, queryRetryDelay } from "./api";
import { AnimatedBadge } from "./components/beui/animated-badge";
import { Input } from "./components/beui/input";
import { EmptyState, ErrorState, LoadingState } from "./states";

function statusStyle(status: string) {
  return status === "active" ? ("success" as const) : ("neutral" as const);
}

export function EntityStatus({ status }: { status: string }) {
  return (
    <AnimatedBadge status={statusStyle(status)} size="sm">
      {status}
    </AnimatedBadge>
  );
}

export function EntitiesPage({
  authDisabled = false,
}: {
  authDisabled?: boolean;
}) {
  const [filter, setFilter] = useState("");
  const query = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({ fetcher: fetch, signal, authDisabled }),
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });
  const matches = useMemo(
    () =>
      query.data?.filter((entity) =>
        entity.name.includes(filter.trim().toLowerCase()),
      ) ?? [],
    [filter, query.data],
  );
  if (query.isPending) return <LoadingState label="Loading entities…" />;
  if (query.error)
    return (
      <ErrorState
        title="Could not load entities"
        error={query.error}
        retry={() => void query.refetch()}
      />
    );
  if (!query.data) return <LoadingState label="Loading entities…" />;
  return (
    <section className="space-y-5">
      <Input
        label="Filter entities by name"
        type="search"
        value={filter}
        onChange={setFilter}
        placeholder="Search names"
      />
      <p className="sr-only" role="status" aria-live="polite">
        {matches.length} {matches.length === 1 ? "result" : "results"}
      </p>
      {query.data.length === 0 ? (
        <EmptyState
          title="No entities"
          description="Published entities will appear here."
        />
      ) : matches.length === 0 ? (
        <EmptyState
          title="No results"
          description="No entity names match your filter."
        />
      ) : (
        <div className="overflow-hidden rounded-lg border bg-card">
          <table className="w-full table-fixed text-left text-sm">
            <thead className="border-b bg-muted/50 text-xs font-medium uppercase tracking-wide text-muted-foreground">
              <tr>
                <th scope="col" className="px-4 py-3">
                  Name
                </th>
                <th scope="col" className="w-22 px-3 py-3">
                  Version
                </th>
                <th scope="col" className="w-30 px-3 py-3">
                  Status
                </th>
                <th scope="col" className="w-52 px-4 py-3 max-[640px]:hidden">
                  Published
                </th>
              </tr>
            </thead>
            <tbody className="divide-y">
              {matches.map((entity) => (
                <tr key={entity.name}>
                  <th scope="row" className="truncate px-4 py-3 font-medium">
                    <Link
                      className="text-primary underline-offset-4 hover:underline"
                      to="/entities/$name"
                      params={{ name: entity.name }}
                    >
                      {entity.name}
                    </Link>
                  </th>
                  <td className="px-3 py-3 tabular-nums">{entity.version}</td>
                  <td className="px-3 py-3">
                    <EntityStatus status={entity.status} />
                  </td>
                  <td className="px-4 py-3 text-muted-foreground max-[640px]:hidden">
                    <time dateTime={entity.created_at}>
                      {new Date(entity.created_at).toLocaleString()}
                    </time>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
