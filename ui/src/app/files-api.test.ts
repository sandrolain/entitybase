import { describe, expect, it, vi } from "vitest";
import { isAllowedFileType, listFiles, uploadFile } from "./files-api";

describe("file metadata and upload rules", () => {
  it("refuses malformed file answers", async () => {
    await expect(
      listFiles("articles", "42", {
        authDisabled: true,
        fetcher: vi.fn(async () => new Response('{"items":[{"id":"bad"}]}')),
      }),
    ).rejects.toThrow("Invalid file response");
  });
  it("accepts exact and wildcard MIME types and refuses other types", () => {
    expect(isAllowedFileType("image/png", ["image/png", "image/jpeg"])).toBe(
      true,
    );
    expect(isAllowedFileType("image/webp", ["image/*"])).toBe(true);
    expect(isAllowedFileType("text/html", ["image/*"])).toBe(false);
  });
  it("sends multipart data with the current record revision", async () => {
    let init: RequestInit | undefined;
    const fetcher = vi.fn(
      async (_input: RequestInfo | URL, options?: RequestInit) => {
        init = options;
        return new Response(
          JSON.stringify({
            id: "f1",
            field: "picture",
            name: "x.png",
            content_type: "image/png",
            size: 1,
            sha256: "x",
            created_at: "",
          }),
        );
      },
    );
    await uploadFile(
      "articles",
      "42",
      "picture",
      new File(["x"], "x.png", { type: "image/png" }),
      9,
      { authDisabled: true, fetcher },
    );
    expect(init?.headers).toMatchObject({ "If-Match": '"9"' });
    expect(init?.body).toBeInstanceOf(FormData);
  });
});
