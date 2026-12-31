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
  it("accepts an absent or string title and rejects any other title type", async () => {
    const fetchWith = (items: string) =>
      listTrash("posts", "", {
        authDisabled: true,
        fetcher: vi.fn(
          async () => new Response(`{"items":[${items}],"next_cursor":""}`),
        ),
      });
    const base =
      '"id":"g","record_id":"r","deleted_at":"2025-01-02T03:04:05Z","expires_at":""';
    const absent = await fetchWith(`{${base}}`);
    expect(absent.items[0]?.title).toBeUndefined();
    const titled = await fetchWith(`{${base},"title":"Alan Turing"}`);
    expect(titled.items[0]?.title).toBe("Alan Turing");
    for (const title of ["null", "7", "true", "[]", "{}"]) {
      await expect(fetchWith(`{${base},"title":${title}}`)).rejects.toThrow(
        "Invalid trash item response",
      );
    }
  });
});
