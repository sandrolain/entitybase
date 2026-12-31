import { QueryClient } from "@tanstack/react-query";
import { queryRetry, queryRetryDelay } from "./request";

export function createQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: queryRetry,
        retryDelay: queryRetryDelay,
        // Sharing would copy the raw numbers kept by parseJson into plain objects.
        structuralSharing: false,
      },
    },
  });
}
