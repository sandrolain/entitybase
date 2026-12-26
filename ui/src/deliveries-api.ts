import { type ApiOptions, apiGet } from "./api";

// The API returns at most this many deliveries and has no further pages.
export const deliveriesLimit = 200;

export type DeliveryStatus = "failed" | "pending";

export interface Delivery {
  id: string;
  entity: string;
  webhook: string;
  event: string;
  record_id: string;
  revision: number;
  occurred_at: string;
  attempts: number;
  next_attempt: string;
  status: DeliveryStatus;
  last_error: string;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function isDelivery(value: unknown, status: DeliveryStatus): value is Delivery {
  return (
    isRecord(value) &&
    typeof value.id === "string" &&
    typeof value.entity === "string" &&
    typeof value.webhook === "string" &&
    typeof value.event === "string" &&
    typeof value.record_id === "string" &&
    Number.isSafeInteger(value.revision) &&
    (value.revision as number) >= 0 &&
    typeof value.occurred_at === "string" &&
    !Number.isNaN(Date.parse(value.occurred_at)) &&
    Number.isSafeInteger(value.attempts) &&
    (value.attempts as number) >= 0 &&
    typeof value.next_attempt === "string" &&
    !Number.isNaN(Date.parse(value.next_attempt)) &&
    value.status === status &&
    typeof value.last_error === "string"
  );
}

export function validateDeliveries(
  value: unknown,
  status: DeliveryStatus,
): Delivery[] {
  if (
    !Array.isArray(value) ||
    !value.every((item) => isDelivery(item, status))
  ) {
    throw new Error("Invalid response for the deliveries list");
  }
  return value;
}

export async function apiGetDeliveries(
  status: DeliveryStatus,
  options: ApiOptions = {},
): Promise<Delivery[]> {
  const response = await apiGet(
    `/_admin/v1/deliveries?status=${status}&limit=${deliveriesLimit}`,
    options,
  );
  return validateDeliveries(response, status);
}
