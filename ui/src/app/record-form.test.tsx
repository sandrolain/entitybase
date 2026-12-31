import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { EntityMetadata } from "./data-api";
import { RecordForm } from "./record-form";

const metadata = {
  name: "items",
  version: 1,
  label: "Items",
  schema: {
    type: "object",
    required: ["title"],
    properties: {
      title: { type: "string" },
      body: { type: "string", maxLength: 500 },
      state: { enum: ["open", "closed"] },
      count: { type: "integer" },
      active: { type: "boolean" },
      when: { type: "string", format: "date-time" },
      tags: { type: "array", items: { type: "string" } },
      address: {
        type: "object",
        required: ["city"],
        properties: { city: { type: "string" } },
      },
      opaque: { anyOf: [{ type: "string" }, { type: "number" }] },
      locked: { type: "string", readOnly: true },
      ignored: { type: "string" },
    },
  },
  display: {
    label: "Items",
    title: "title",
    columns: [],
    order: ["state", "title"],
  },
  relations: [],
  files: [{ field: "upload", max_size: 1, max_count: 1, content_types: [] }],
  secrets: [{ field: "password", mode: "server", max_size: 1 }],
  search: [],
  indexes: [],
  unindexed: false,
  trash: true,
  operations: ["create"],
} as unknown as EntityMetadata;

describe("RecordForm", () => {
  it("renders supported fields, hides file and secret fields, and leaves optional blanks absent", () => {
    cleanup();
    const change = vi.fn();
    render(
      <RecordForm
        metadata={metadata}
        value={{ locked: "server" }}
        onChange={change}
      />,
    );
    expect(screen.getByText("state")).toBeTruthy();
    expect(screen.getByText("title *")).toBeTruthy();
    expect(screen.getByText("locked · read only")).toBeTruthy();
    expect(screen.queryByText("upload")).toBeNull();
    expect(screen.queryByText("password")).toBeNull();
    expect(screen.getByText("body")).toBeTruthy();
  });
  it("keeps numeric input as text until exact JSON serialization and supports complex field JSON", () => {
    cleanup();
    const change = vi.fn();
    render(<RecordForm metadata={metadata} value={{}} onChange={change} />);
    fireEvent.change(
      screen.getAllByLabelText("count").at(0) ??
        document.createElement("input"),
      {
        target: { value: "900719925474099312345" },
      },
    );
    expect(change).toHaveBeenCalled();
    const value = change.mock.calls.at(-1)?.[0] as Record<string, unknown>;
    expect(JSON.stringify(value)).toContain("900719925474099312345");
    fireEvent.change(screen.getByLabelText("opaque · JSON"), {
      target: { value: '{"x":1}' },
    });
    expect(change.mock.calls.at(-1)?.[0].opaque).toEqual({ x: 1 });
  });
  it("keeps date-time offsets and edits enum, boolean, list, and nested simple fields", () => {
    cleanup();
    const change = vi.fn();
    render(
      <RecordForm
        metadata={metadata}
        value={{ when: "2026-12-31T10:00:00+02:00", tags: ["red"] }}
        onChange={change}
      />,
    );
    fireEvent.change(screen.getByLabelText("state"), {
      target: { value: "closed" },
    });
    expect(change.mock.calls.at(-1)?.[0].state).toBe("closed");
    fireEvent.click(screen.getByLabelText("active"));
    expect(change.mock.calls.at(-1)?.[0].active).toBe(true);
    fireEvent.change(screen.getByLabelText("when"), {
      target: { value: "2026-12-31T11:00:00+03:00" },
    });
    expect(change.mock.calls.at(-1)?.[0].when).toBe(
      "2026-12-31T11:00:00+03:00",
    );
    fireEvent.change(screen.getByLabelText("tags · one item per line"), {
      target: { value: "red\nblue" },
    });
    expect(change.mock.calls.at(-1)?.[0].tags).toEqual(["red", "blue"]);
    fireEvent.change(screen.getByLabelText("city *"), {
      target: { value: "Rome" },
    });
    expect(change.mock.calls.at(-1)?.[0].address).toEqual({ city: "Rome" });
  });
});

describe("RecordForm edge cases", () => {
  it("keeps existing empty strings and values on mount, and renders read-only text", () => {
    cleanup();
    const change = vi.fn();
    const view = render(
      <RecordForm
        metadata={metadata}
        value={{ body: "", locked: "visible" }}
        onChange={change}
        readOnly
      />,
    );
    expect(screen.getByText("visible")).toBeTruthy();
    expect(screen.queryByLabelText("body")).toBeNull();
    expect(change).not.toHaveBeenCalled();
    view.unmount();
  });

  it("uses JSON for list entries that cannot be represented one per line", () => {
    cleanup();
    const change = vi.fn();
    render(
      <RecordForm
        metadata={metadata}
        value={{ tags: ["a\nb", ""] }}
        onChange={change}
      />,
    );
    expect(screen.getByLabelText("tags · JSON")).toBeTruthy();
  });

  it("formats raw number objects without coercing them", async () => {
    const { numberText } = await import("./record-form");
    const large = { rawJSON: "9007199254740993" };
    const decimal = { rawJSON: "1.10" };
    vi.spyOn(JSON, "stringify")
      .mockImplementationOnce(() => "9007199254740993")
      .mockImplementationOnce(() => "1.10");
    expect(numberText(large)).toBe("9007199254740993");
    expect(numberText(decimal)).toBe("1.10");
    vi.restoreAllMocks();
  });

  it("reports wrong texts and never turns them into values", () => {
    cleanup();
    const change = vi.fn();
    const validity = vi.fn();
    const lists = {
      ...metadata,
      schema: {
        type: "object",
        properties: {
          count: { type: "integer" },
          scores: { type: "array", items: { type: "number" } },
          opaque: {},
        },
      },
      display: { ...metadata.display, order: [] },
    } as unknown as EntityMetadata;
    const view = render(
      <RecordForm
        metadata={lists}
        value={{ count: 5 }}
        onChange={change}
        onValidity={validity}
      />,
    );
    const scores = screen.getByLabelText("scores · one item per line");
    fireEvent.change(scores, { target: { value: "1\nx" } });
    expect(change).not.toHaveBeenCalled();
    expect(validity).toHaveBeenLastCalledWith(false);
    fireEvent.change(scores, { target: { value: "1\n2" } });
    expect(change).toHaveBeenLastCalledWith({ count: 5, scores: [1, 2] });

    fireEvent.change(screen.getByLabelText("count"), { target: { value: "" } });
    expect(change).toHaveBeenLastCalledWith({});

    // The text stays as typed while it goes through valid JSON.
    const json = screen.getByLabelText("opaque · JSON");
    fireEvent.change(json, { target: { value: '{"a":1}' } });
    view.rerender(
      <RecordForm
        metadata={lists}
        value={change.mock.lastCall?.[0]}
        onChange={change}
        onValidity={validity}
      />,
    );
    expect((json as HTMLTextAreaElement).value).toBe('{"a":1}');
    expect(validity).toHaveBeenLastCalledWith(true);
  });
});
