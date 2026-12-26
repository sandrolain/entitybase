import { useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { isEntityName, queryRetry, queryRetryDelay } from "./api";
import { CopyButton } from "./copy-button";
import {
  apiGetDeliveries,
  type Delivery,
  type DeliveryStatus,
  deliveriesLimit,
} from "./deliveries-api";
import { EmptyState, ErrorState, LoadingState } from "./states";

function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 gap-1.5">
      <dt className="shrink-0 text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-all tabular-nums">{children}</dd>
    </div>
  );
}

function DeliveryCard({ delivery }: { delivery: Delivery }) {
  return (
    <article className="min-w-0 space-y-3 rounded-lg border bg-card p-4 sm:p-5">
      <div className="flex min-w-0 flex-wrap items-start justify-between gap-x-4 gap-y-1">
        <h3 className="min-w-0 break-all font-semibold">{delivery.webhook}</h3>
        <time
          className="text-xs leading-6 text-muted-foreground"
          dateTime={delivery.occurred_at}
        >
          {new Date(delivery.occurred_at).toLocaleString()}
        </time>
      </div>
      <p className="break-words text-sm font-medium text-destructive">
        {delivery.last_error || (
          <span className="font-normal text-muted-foreground">
            No error reported
          </span>
        )}
      </p>
      <dl className="flex min-w-0 flex-wrap gap-x-5 gap-y-1 text-sm">
        <Fact label="Entity">
          {isEntityName(delivery.entity) ? (
            <Link
              className="font-medium text-primary underline-offset-4 hover:underline"
              to="/entities/$name"
              params={{ name: delivery.entity }}
            >
              {delivery.entity}
            </Link>
          ) : (
            delivery.entity
          )}
        </Fact>
        <Fact label="Event">{delivery.event}</Fact>
        <Fact label="Revision">{delivery.revision}</Fact>
        <Fact label="Attempts">{delivery.attempts}</Fact>
        {delivery.status === "pending" && (
          <Fact label="Next attempt">
            <time dateTime={delivery.next_attempt}>
              {new Date(delivery.next_attempt).toLocaleString()}
            </time>
          </Fact>
        )}
      </dl>
      <div className="flex min-w-0 flex-wrap items-end justify-between gap-3 border-t pt-3">
        <dl className="min-w-0 space-y-1 font-mono text-xs">
          <Fact label="Record">{delivery.record_id}</Fact>
          <Fact label="Delivery">{delivery.id}</Fact>
        </dl>
        <CopyButton value={delivery.record_id} label="Copy record ID" />
      </div>
    </article>
  );
}

export function DeliveriesPage({
  authDisabled = false,
}: {
  authDisabled?: boolean;
}) {
  const { status: requestedStatus } = useSearch({ from: "/deliveries" });
  const status: DeliveryStatus =
    requestedStatus === "pending" ? "pending" : "failed";
  const navigate = useNavigate({ from: "/deliveries" });
  const query = useQuery({
    queryKey: ["deliveries", status],
    queryFn: ({ signal }) =>
      apiGetDeliveries(status, { fetcher: fetch, signal, authDisabled }),
    retry: queryRetry,
    retryDelay: queryRetryDelay,
    // Opening a list loads it again; after that only Refresh does.
    staleTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });
  const title =
    status === "failed" ? "failed deliveries" : "pending deliveries";

  return (
    <section className="min-w-0 space-y-5">
      <div className="flex flex-wrap items-end justify-between gap-3">
        <fieldset className="inline-flex rounded-md border bg-card p-1">
          <legend className="sr-only">Delivery status</legend>
          {(["failed", "pending"] as const).map((item) => (
            <button
              key={item}
              type="button"
              aria-pressed={status === item}
              onClick={() =>
                void navigate({
                  search: (previous: { status?: string }) => ({
                    ...previous,
                    status: item === "failed" ? undefined : item,
                  }),
                })
              }
              className="rounded px-3 py-1.5 text-sm font-medium aria-pressed:bg-primary aria-pressed:text-primary-foreground"
            >
              {item === "failed" ? "Failed" : "Pending"}
            </button>
          ))}
        </fieldset>
        <div className="flex flex-wrap items-center gap-3 text-sm text-muted-foreground">
          {query.dataUpdatedAt > 0 && (
            <span>
              Last updated{" "}
              <time dateTime={new Date(query.dataUpdatedAt).toISOString()}>
                {new Date(query.dataUpdatedAt).toLocaleTimeString()}
              </time>
            </span>
          )}
          <button
            type="button"
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
            className="rounded-md border bg-card px-3 py-2 font-medium text-foreground hover:bg-muted disabled:opacity-50"
          >
            {query.isFetching ? "Refreshing…" : "Refresh"}
          </button>
        </div>
      </div>
      {query.isPending ? (
        <LoadingState label={`Loading ${title}…`} />
      ) : !query.data ? (
        <ErrorState
          title={`Could not load ${title}`}
          error={query.error}
          retry={() => void query.refetch()}
        />
      ) : (
        <>
          {query.isError && (
            <ErrorState
              title={`Could not refresh ${title}`}
              error={query.error}
              retry={() => void query.refetch()}
            />
          )}
          <p className="text-sm text-muted-foreground" role="status">
            {query.data.length === deliveriesLimit
              ? `Showing the first ${deliveriesLimit} deliveries. There may be more.`
              : `${query.data.length} ${query.data.length === 1 ? "delivery" : "deliveries"}`}
          </p>
          {query.data.length === 0 ? (
            <EmptyState
              title={
                status === "failed"
                  ? "No failed deliveries"
                  : "No pending deliveries"
              }
            />
          ) : (
            <div className="min-w-0 space-y-3">
              {query.data.map((delivery) => (
                <DeliveryCard key={delivery.id} delivery={delivery} />
              ))}
            </div>
          )}
        </>
      )}
      <p className="text-xs text-muted-foreground">
        If tenants are enabled, only your tenant&apos;s deliveries are listed.
      </p>
    </section>
  );
}
