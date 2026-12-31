import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { RelationField } from "./relation-picker";

vi.mock("./data-api", () => ({
  getEntityMetadata: vi.fn(async () => ({
    display: { title: "title" },
    search: [],
  })),
}));
vi.mock("./records-api", () => ({
  getRecord: vi.fn(async (_entity: string, id: string) => ({
    id,
    data: { title: `Title ${id}` },
  })),
  listRecords: vi.fn(async () => ({
    items: [{ id: "2", data: { title: "Title 2" } }],
    next_cursor: "",
  })),
}));
afterEach(cleanup);
function renderField(
  props: Partial<React.ComponentProps<typeof RelationField>> = {},
) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <RelationField
        name="Owner"
        entity="people"
        accessible
        value={["missing"]}
        many
        onChange={vi.fn()}
        {...props}
      />
    </QueryClientProvider>,
  );
}

describe("RelationField", () => {
  it("keeps selected missing records visible by ID and removes one item only", async () => {
    const change = vi.fn();
    renderField({ value: ["missing", "keep"], onChange: change });
    expect(await screen.findByText("missing")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Remove missing" }));
    expect(change).toHaveBeenCalledWith(["keep"]);
  });
  it("uses plain ID lines when the related entity is inaccessible", () => {
    const change = vi.fn();
    renderField({ accessible: false, value: ["a", "b"], onChange: change });
    fireEvent.change(screen.getByRole("textbox", { name: "Owner" }), {
      target: { value: "a\nb\nc" },
    });
    expect(change).toHaveBeenCalledWith(["a", "b", "c"]);
  });
  it("does not request the picker list until opened", async () => {
    const { listRecords } = await import("./records-api");
    vi.mocked(listRecords).mockClear();
    renderField({ value: [] });
    expect(listRecords).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Add record" }));
    expect(
      await screen.findByRole("combobox", { name: "Add Owner" }),
    ).toBeTruthy();
    expect(listRecords).toHaveBeenCalled();
  });
});
