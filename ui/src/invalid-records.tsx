import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useState } from "react";
import {
  ApiError,
  apiGetEntities,
  isEntityName,
  queryRetry,
  queryRetryDelay,
} from "./api";
import { CopyButton } from "./copy-button";
import {
  apiGetInvalidRecords,
  type InvalidRecord,
} from "./invalid-records-api";
import { JsonCode } from "./json-code";
import { Select } from "./select";
import { EmptyState, ErrorState, LoadingState } from "./states";

function isNotFound(error: unknown) {
  return error instanceof ApiError && error.status === 404;
}

function RecordCard({
  record,
  index,
}: {
  record: InvalidRecord;
  index: number;
}) {
  const [expanded, setExpanded] = useState(false);
  const recordJson = JSON.stringify(record.data, null, 2);
  const contentId = `invalid-record-content-${index}`;
  const reasons = [
    ...new Set(
      record.warnings?.map(
        (warning) => `${warning.path || "record"}: ${warning.message}`,
      ),
    ),
  ];
  return (
    <article className="min-w-0 space-y-4 rounded-lg border bg-card p-4 sm:p-5">
      <div className="grid min-w-0 gap-3 sm:grid-cols-[minmax(0,1fr)_auto] sm:items-start">
        <div className="min-w-0">
          <div className="flex min-w-0 items-start gap-2">
            <h3 className="min-w-0 flex-1 break-all font-mono text-sm font-semibold">
              {record.id}
            </h3>
            <CopyButton value={record.id} label="Copy ID" />
          </div>
          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
            <span>
              Revision{" "}
              <span className="tabular-nums text-foreground">
                {record.revision}
              </span>
            </span>
            <span>
              Schema version{" "}
              <span className="tabular-nums text-foreground">
                {record.schema_version}
              </span>
            </span>
          </div>
        </div>
        <div className="text-xs text-muted-foreground sm:text-right">
          <span className="block">Modified</span>
          <time
            className="mt-1 block text-foreground"
            dateTime={record.updated_at}
          >
            {new Date(record.updated_at).toLocaleString()}
          </time>
        </div>
      </div>
      <section
        aria-label={`Reasons record ${record.id} is invalid`}
        className="min-w-0"
      >
        <h4 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
          Reasons
        </h4>
        {reasons.length > 0 ? (
          <ul className="mt-1 list-inside list-disc break-words text-sm">
            {reasons.map((reason) => (
              <li key={reason}>{reason}</li>
            ))}
          </ul>
        ) : (
          <p className="mt-1 break-words text-sm text-muted-foreground">
            No reason reported. A referenced record may be missing.
          </p>
        )}
      </section>
      <div className="min-w-0 border-t pt-3">
        <button
          type="button"
          aria-expanded={expanded}
          aria-controls={contentId}
          className="rounded-md text-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          onClick={() => setExpanded((open) => !open)}
        >
          {expanded ? "Hide record data" : "Show record data"}
        </button>
        {expanded && (
          <div id={contentId} className="mt-3 min-w-0 space-y-2">
            <div className="flex items-center justify-between gap-3">
              <h4 className="text-xs font-medium uppercase tracking-wide text-muted-foreground">
                Record data
              </h4>
              <CopyButton value={recordJson} label="Copy record" />
            </div>
            <section
              aria-label={`JSON data for record ${record.id}`}
              // biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard access is needed to scroll long JSON.
              tabIndex={0}
              className="max-h-80 min-w-0 overflow-auto rounded-md border bg-muted/30 p-3 text-xs leading-5 focus-visible:ring-2 focus-visible:ring-ring"
            >
              <pre className="whitespace-pre-wrap break-all">
                <JsonCode json={recordJson} />
              </pre>
            </section>
          </div>
        )}
      </div>
    </article>
  );
}

export function InvalidRecordsPage({
  authDisabled = false,
}: {
  authDisabled?: boolean;
}) {
  const { entity } = useSearch({ from: "/invalid-records" });
  const entities = useQuery({
    queryKey: ["entities"],
    queryFn: ({ signal }) =>
      apiGetEntities({ fetcher: fetch, signal, authDisabled }),
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });
  const validEntity = typeof entity === "string" && isEntityName(entity);
  const records = useInfiniteQuery({
    queryKey: ["invalid-records", entity],
    enabled: validEntity,
    initialPageParam: undefined as string | undefined,
    queryFn: ({ pageParam, signal }) =>
      apiGetInvalidRecords(entity as string, pageParam, {
        fetcher: fetch,
        signal,
        authDisabled,
      }),
    getNextPageParam: (lastPage) => lastPage.next_cursor || undefined,
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });

  const recordsById = new Map<string, InvalidRecord>();
  for (const page of records.data?.pages ?? []) {
    for (const record of page.items)
      if (!recordsById.has(record.id)) recordsById.set(record.id, record);
  }
  const items = [...recordsById.values()];

  function content() {
    if (!entity)
      return (
        <EmptyState
          title="Choose an entity"
          description="Select an entity to view its invalid records."
        />
      );
    if (!validEntity || (!records.data && isNotFound(records.error)))
      return <EmptyState title="Entity not found" />;
    if (records.isPending)
      return <LoadingState label="Loading invalid records…" />;
    if (!records.data)
      return (
        <ErrorState
          title="Could not load invalid records"
          error={records.error}
          retry={() => void records.refetch()}
        />
      );
    if (items.length === 0 && !records.hasNextPage)
      return <EmptyState title="No invalid records" />;
    return (
      <>
        <p className="text-sm text-muted-foreground" role="status">
          {records.hasNextPage
            ? `${items.length} loaded`
            : `All ${items.length} loaded`}
        </p>
        <div className="min-w-0 space-y-3">
          {items.map((record, index) => (
            <RecordCard key={record.id} record={record} index={index} />
          ))}
        </div>
        {records.isFetchNextPageError ? (
          <ErrorState
            title="Could not load more invalid records"
            error={records.error}
            retry={() => void records.fetchNextPage()}
          />
        ) : records.hasNextPage ? (
          <button
            type="button"
            disabled={records.isFetchingNextPage}
            onClick={() => void records.fetchNextPage()}
            className="rounded-md border bg-card px-4 py-2 text-sm font-medium hover:bg-muted disabled:opacity-50"
          >
            {records.isFetchingNextPage ? "Loading…" : "Load more"}
          </button>
        ) : null}
      </>
    );
  }

  return (
    <section className="space-y-5">
      <EntityPicker
        value={validEntity ? entity : ""}
        options={entities.data?.map((item) => item.name) ?? []}
        loading={entities.isPending}
      />
      {content()}
      <p className="text-xs text-muted-foreground">
        If tenants are enabled, only your tenant&apos;s records are listed.
      </p>
    </section>
  );
}

function EntityPicker({
  value,
  options,
  loading,
}: {
  value: string;
  options: string[];
  loading: boolean;
}) {
  const navigate = useNavigate({ from: "/invalid-records" });
  return (
    <div className="flex flex-wrap items-end justify-between gap-3">
      <div className="grid min-w-0 flex-1 gap-1.5 text-sm font-medium sm:max-w-sm">
        <label htmlFor="invalid-entity">Entity</label>
        <Select
          id="invalid-entity"
          value={value}
          disabled={loading}
          onChange={(event) =>
            void navigate({
              search: (previous: { entity?: string }) => ({
                ...previous,
                entity: event.target.value || undefined,
              }),
            })
          }
          className="w-full min-w-0 rounded-md border bg-card px-3 py-2 text-sm font-normal"
        >
          <option value="">Choose an entity</option>
          {options.map((name) => (
            <option key={name} value={name}>
              {name}
            </option>
          ))}
        </Select>
      </div>
      {value && isEntityName(value) && (
        <Link
          to="/entities/$name"
          params={{ name: value }}
          className="mb-2 text-sm font-medium text-primary underline-offset-4 hover:underline"
        >
          Entity details
        </Link>
      )}
    </div>
  );
}
