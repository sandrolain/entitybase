import { useQuery } from "@tanstack/react-query";
import {
  Link,
  useLocation,
  useNavigate,
  useParams,
  useSearch,
} from "@tanstack/react-router";
import { apiGetEntity, isEntityName, queryRetry, queryRetryDelay } from "./api";
import type { AppConfig } from "./config";
import { CopyButton } from "./copy-button";
import { commandStyle, EntityStatus } from "./entities";
import { JsonCode } from "./json-code";
import { usePublishPermission } from "./permissions";
import { PermissionsSection } from "./permissions-section";
import { EmptyState, ErrorState, LoadingState } from "./states";

declare module "@tanstack/react-router" {
  interface HistoryState {
    /** Set by the editor when it opens the version it has published. */
    published?: { version: number; invalid: number };
  }
}

export function EntityDetailPage({ config }: { config: AppConfig }) {
  const authDisabled = config.auth_disabled;
  const permission = usePublishPermission(config);
  const { name } = useParams({ from: "/entities/$name" });
  const { version: requestedVersion } = useSearch({ from: "/entities/$name" });
  const navigate = useNavigate({ from: "/entities/$name" });
  const published = useLocation({ select: ({ state }) => state.published });
  const query = useQuery({
    queryKey: ["entity", name],
    queryFn: ({ signal }) =>
      apiGetEntity(name, { fetcher: fetch, signal, authDisabled }),
    enabled: isEntityName(name),
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });
  if (
    !isEntityName(name) ||
    (query.error &&
      query.error instanceof Error &&
      "status" in query.error &&
      query.error.status === 404)
  ) {
    return <EmptyState title="Entity not found" />;
  }
  if (query.isPending) return <LoadingState label="Loading entity…" />;
  if (query.error)
    return (
      <ErrorState
        title="Could not load entity"
        error={query.error}
        retry={() => void query.refetch()}
      />
    );
  if (!query.data) return <LoadingState label="Loading entity…" />;
  const entity = query.data;
  const selected =
    entity.versions.find((item) => item.version === requestedVersion) ?? entity;
  const definition = JSON.stringify(selected.definition, null, 2);
  return (
    <section className="space-y-6">
      {published?.version === entity.version && (
        <p role="status" className="rounded-lg border bg-card p-4 text-sm">
          Version {published.version} is published.
          {published.invalid > 0 && (
            <>
              {" "}
              The check found records that do not match it.{" "}
              <Link
                to="/invalid-records"
                search={{ entity: name }}
                className="font-medium text-primary underline-offset-4 hover:underline"
              >
                Show the invalid records
              </Link>
            </>
          )}
        </p>
      )}
      <div className="flex min-h-9 items-center justify-between gap-3">
        <Link
          to="/entities"
          className="text-sm font-medium text-primary underline-offset-4 hover:underline"
        >
          ← All entities
        </Link>
        {permission.status === "allowed" && (
          <Link
            to="/entities/$name/edit"
            params={{ name }}
            className={commandStyle}
          >
            Edit
          </Link>
        )}
      </div>
      <div className="grid gap-3 rounded-lg border bg-card p-5 sm:grid-cols-2">
        <div>
          <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
            Status
          </p>
          <div className="mt-2">
            <EntityStatus status={entity.status} />
          </div>
        </div>
        <div>
          <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
            Current version
          </p>
          <p className="mt-2 tabular-nums">{entity.version}</p>
        </div>
        <div>
          <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
            Published
          </p>
          <time className="mt-2 block text-sm" dateTime={entity.created_at}>
            {new Date(entity.created_at).toLocaleString()}
          </time>
        </div>
        <div className="min-w-0">
          <p className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
            Hash
          </p>
          <div className="mt-2 flex min-w-0 items-center gap-2">
            <code className="min-w-0 truncate text-sm">{entity.hash}</code>
            <CopyButton value={entity.hash} label="Copy hash" />
          </div>
        </div>
        <Link
          to="/invalid-records"
          search={{ entity: name }}
          className="text-sm font-medium text-primary underline-offset-4 hover:underline"
        >
          Invalid records
        </Link>
      </div>
      <div className="grid gap-5 lg:grid-cols-[minmax(12rem,0.7fr)_minmax(0,1.8fr)]">
        <section className="space-y-3" aria-labelledby="versions-heading">
          <h2 id="versions-heading" className="text-sm font-semibold">
            Versions
          </h2>
          <ol className="divide-y rounded-lg border bg-card">
            {[...entity.versions]
              .sort((a, b) => b.version - a.version)
              .map((item) => (
                <li key={item.version}>
                  <button
                    type="button"
                    aria-current={
                      selected.version === item.version ? "true" : undefined
                    }
                    onClick={() =>
                      void navigate({
                        search: (previous: { version?: number }) => ({
                          ...previous,
                          version:
                            item.version === entity.version
                              ? undefined
                              : item.version,
                        }),
                      })
                    }
                    className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left text-sm hover:bg-muted aria-[current=true]:font-semibold"
                  >
                    <span>
                      Version {item.version}
                      {item.version === entity.version ? " (current)" : ""}
                    </span>
                    <time
                      className="text-xs text-muted-foreground"
                      dateTime={item.created_at}
                    >
                      {new Date(item.created_at).toLocaleDateString()}
                    </time>
                  </button>
                </li>
              ))}
          </ol>
        </section>
        <section
          className="min-w-0 space-y-3"
          aria-labelledby="definition-heading"
        >
          <div className="flex items-center justify-between gap-3">
            <h2 id="definition-heading" className="text-sm font-semibold">
              Definition · version {selected.version}
            </h2>
            <CopyButton value={definition} label="Copy definition" />
          </div>
          <section
            aria-label={`Definition for version ${selected.version}`}
            // biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard access is needed to scroll long definitions.
            tabIndex={0}
            className="max-h-[70vh] overflow-auto rounded-lg border bg-card p-4 text-xs leading-5 focus-visible:ring-2 focus-visible:ring-ring"
          >
            <pre>
              <JsonCode json={definition} />
            </pre>
          </section>
        </section>
      </div>
      {selected.version === entity.version && (
        <PermissionsSection
          config={config}
          name={name}
          version={entity.version}
          definition={entity.definition}
        />
      )}
    </section>
  );
}
