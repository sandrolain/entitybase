import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as data from "./data-api";
import * as trash from "./trash-api";
import { TrashPage } from "./trash-page";

vi.mock("./data-api", async (load) => ({
  ...(await load<typeof import("./data-api")>()),
  getEntityMetadata: vi.fn(),
}));
vi.mock("./trash-api", async (load) => ({
  ...(await load<typeof import("./trash-api")>()),
  listTrash: vi.fn(),
  restoreTrash: vi.fn(),
  permanentlyDeleteTrash: vi.fn(),
}));
const item = {
  id: "group",
  record_id: "record-1",
  deleted_at: "2025-01-02T03:04:05Z",
  expires_at: "0001-01-01T00:00:00Z",
};
beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(data.getEntityMetadata).mockResolvedValue({
    operations: ["restore"],
  } as never);
  vi.mocked(trash.listTrash).mockResolvedValue({
    items: [item],
    next_cursor: "",
  });
});
afterEach(cleanup);
describe("TrashPage permissions", () => {
  it("shows only allowed operations and confirms permanent deletion when allowed", async () => {
    vi.mocked(data.getEntityMetadata).mockResolvedValue({
      operations: ["restore"],
    } as never);
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TrashPage entity="posts" />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("record-1")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Restore" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Delete forever" }));
    expect(confirm).toHaveBeenCalledWith(
      "Permanently delete record “record-1”? This cannot be undone.",
    );
    expect(trash.permanentlyDeleteTrash).not.toHaveBeenCalled();
    confirm.mockRestore();
  });
  it("hides every action without the permission to restore", async () => {
    vi.mocked(data.getEntityMetadata).mockResolvedValue({
      operations: ["read", "delete"],
    } as never);
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TrashPage entity="posts" />
      </QueryClientProvider>,
    );
    expect(await screen.findByText("record-1")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Restore" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Delete forever" })).toBeNull();
  });
});
