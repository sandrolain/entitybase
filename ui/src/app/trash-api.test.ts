import { describe, expect, it, vi } from "vitest";
import { listTrash } from "./trash-api";

describe("trash API answers", () => {
  it("rejects malformed trash items and cursors", async () => {
    await expect(
      listTrash("posts", "", {
        authDisabled: true,
        fetcher: vi.fn(
          async () =>
            new Response(
              '{"items":[{"id":"g","record_id":"r","deleted_at":"bad","expires_at":""}],"next_cursor":""}',
            ),
        ),
      }),
    ).rejects.toThrow("Invalid trash item response");
    await expect(
      listTrash("posts", "", {
        authDisabled: true,
        fetcher: vi.fn(
          async () => new Response('{"items":[],"next_cursor":3}'),
        ),
      }),
    ).rejects.toThrow("Invalid trash response");
  });
});
