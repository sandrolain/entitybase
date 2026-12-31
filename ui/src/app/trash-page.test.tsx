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
    expect(
      screen.queryByRole("button", { name: "Restore record-1" }),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", { name: "Delete forever record-1" }),
    );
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
    expect(
      screen.queryByRole("button", { name: "Restore record-1" }),
    ).toBeNull();
    expect(
      screen.queryByRole("button", { name: "Delete forever record-1" }),
    ).toBeNull();
  });
});
describe("TrashPage titles", () => {
  const renderPage = () =>
    render(
      <QueryClientProvider client={new QueryClient()}>
        <TrashPage entity="posts" />
      </QueryClientProvider>,
    );
  it("shows the title as the heading and the record ID below it", async () => {
    vi.mocked(trash.listTrash).mockResolvedValue({
      items: [{ ...item, title: "Alan Turing" }],
      next_cursor: "",
    });
    renderPage();
    expect(
      await screen.findByRole("heading", { level: 3, name: "Alan Turing" }),
    ).toBeTruthy();
    expect(screen.getByText("record-1").tagName).toBe("P");
    expect(screen.queryByRole("heading", { name: "record-1" })).toBeNull();
  });
  it("shows the record ID as the heading when there is no title", async () => {
    renderPage();
    const heading = await screen.findByRole("heading", {
      level: 3,
      name: "record-1",
    });
    expect(heading).toBeTruthy();
    expect(screen.getAllByText("record-1")).toHaveLength(1);
  });
  it("treats a blank title as no title", async () => {
    vi.mocked(trash.listTrash).mockResolvedValue({
      items: [{ ...item, title: "   " }],
      next_cursor: "",
    });
    renderPage();
    expect(
      await screen.findByRole("heading", { level: 3, name: "record-1" }),
    ).toBeTruthy();
    expect(screen.getAllByText("record-1")).toHaveLength(1);
    expect(
      screen.getByRole("button", { name: "Restore record-1" }),
    ).toBeTruthy();
  });
  it("renders the title as plain text, never as HTML", async () => {
    vi.mocked(trash.listTrash).mockResolvedValue({
      items: [{ ...item, title: '<img src="x" alt="boom">' }],
      next_cursor: "",
    });
    const { container } = renderPage();
    expect(
      await screen.findByRole("heading", {
        level: 3,
        name: '<img src="x" alt="boom">',
      }),
    ).toBeTruthy();
    expect(container.querySelector("img")).toBeNull();
  });
  it("tells records with the same title apart in button names and confirmation", async () => {
    vi.mocked(trash.listTrash).mockResolvedValue({
      items: [
        { ...item, id: "a", record_id: "record-1", title: "Alan Turing" },
        { ...item, id: "b", record_id: "record-2", title: "Alan Turing" },
      ],
      next_cursor: "",
    });
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    renderPage();
    expect(
      await screen.findByRole("button", {
        name: "Restore Alan Turing (record-1)",
      }),
    ).toBeTruthy();
    expect(
      screen.getByRole("button", {
        name: "Restore Alan Turing (record-2)",
      }),
    ).toBeTruthy();
    fireEvent.click(
      screen.getByRole("button", {
        name: "Delete forever Alan Turing (record-2)",
      }),
    );
    expect(confirm).toHaveBeenCalledWith(
      "Permanently delete record “Alan Turing” (record-2)? This cannot be undone.",
    );
    expect(trash.permanentlyDeleteTrash).not.toHaveBeenCalled();
    confirm.mockRestore();
  });
});
