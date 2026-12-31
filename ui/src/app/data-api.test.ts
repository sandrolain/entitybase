import { beforeEach, describe, expect, it, vi } from "vitest";
import { resetCallbackForTests } from "../auth";
import {
  getEntities,
  getEntityMetadata,
  getRecordPermissions,
} from "./data-api";

beforeEach(() => resetCallbackForTests());

describe("dashboard data API", () => {
  it("parses the entity list and refuses malformed entries", async () => {
    const fetcher = vi.fn().mockResolvedValue(
      new Response(
        JSON.stringify({
          items: [
            { name: "customers", label: "Customers", operations: ["read"] },
          ],
        }),
      ),
    );
    await expect(getEntities({ fetcher, authDisabled: true })).resolves.toEqual(
      [{ name: "customers", label: "Customers", operations: ["read"] }],
    );
    fetcher.mockResolvedValue(
      new Response(
        '{"items":[{"name":"bad-name","label":"Bad","operations":[]}]}',
      ),
    );
    await expect(getEntities({ fetcher, authDisabled: true })).rejects.toThrow(
      "Invalid entities response",
    );
  });

  it("validates metadata and permissions shapes", async () => {
    const metadata = {
      name: "customers",
      version: 1,
      label: "Customers",
      schema: {},
      display: { label: "Customer", title: "Customer", columns: [], order: [] },
      relations: [],
      files: [],
      secrets: [],
      search: [],
      indexes: [],
      unindexed: false,
      trash: true,
      operations: [],
    };
    const fetcher = vi
      .fn()
      .mockResolvedValue(new Response(JSON.stringify(metadata)));
    await expect(
      getEntityMetadata("customers", { fetcher, authDisabled: true }),
    ).resolves.toMatchObject({ name: "customers", version: 1 });
    fetcher.mockResolvedValue(
      new Response(
        JSON.stringify({
          ...metadata,
          display: { ...metadata.display, columns: "bad" },
        }),
      ),
    );
    await expect(
      getEntityMetadata("customers", { fetcher, authDisabled: true }),
    ).rejects.toThrow("Invalid entity metadata response");
    fetcher.mockResolvedValue(
      new Response(
        '{"operations":{"read":true,"update":false,"delete":false,"reveal":true}}',
      ),
    );
    await expect(
      getRecordPermissions("customers", "42", { fetcher, authDisabled: true }),
    ).resolves.toMatchObject({ operations: { read: true } });
    fetcher.mockResolvedValue(
      new Response(
        '{"operations":{"read":true,"update":0,"delete":false,"reveal":true}}',
      ),
    );
    await expect(
      getRecordPermissions("customers", "42", { fetcher, authDisabled: true }),
    ).rejects.toThrow("Invalid record permissions response");
  });

  it("keeps numeric spelling exact and rejects unsafe path parts", async () => {
    const fetcher = vi
      .fn()
      .mockResolvedValue(
        new Response(
          '{"items":[{"name":"customers","label":null,"operations":["read"]}]}',
        ),
      );
    await getEntities({ fetcher, authDisabled: true });
    expect(fetcher.mock.calls[0]?.[0]).toBe("/api/v1/entities");
    await expect(
      getEntityMetadata("../x", { fetcher, authDisabled: true }),
    ).rejects.toThrow("Invalid entity name");
    await expect(
      getRecordPermissions("customers", "../x", {
        fetcher,
        authDisabled: true,
      }),
    ).rejects.toThrow("Invalid record ID");
  });
});
