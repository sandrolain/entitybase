import { useQuery } from "@tanstack/react-query";
import { apiGetCaller, queryRetry, queryRetryDelay } from "./api";
import type { AppConfig } from "./config";

export interface PublishPermission {
  status: "pending" | "allowed" | "denied" | "error";
  /** Identifies the caller; empty until the answer arrives. */
  subject: string;
  error: unknown;
  retry: () => void;
}

/** Tells which commands to show. The server checks the permission on its own. */
export function usePublishPermission(config: AppConfig): PublishPermission {
  const writes = config.writes === true;
  const caller = useQuery({
    queryKey: ["caller"],
    queryFn: ({ signal }) =>
      apiGetCaller({
        fetcher: fetch,
        signal,
        authDisabled: config.auth_disabled,
      }),
    enabled: writes,
    // The answer depends only on the token, and a new sign-in clears the cache.
    staleTime: Number.POSITIVE_INFINITY,
    retry: queryRetry,
    retryDelay: queryRetryDelay,
  });
  let status: PublishPermission["status"] = "denied";
  if (writes) {
    if (caller.isPending) status = "pending";
    else if (caller.isError) status = "error";
    else if (caller.data.can_publish) status = "allowed";
  }
  return {
    status,
    subject: caller.data?.subject ?? "",
    error: caller.error,
    retry: () => void caller.refetch(),
  };
}
