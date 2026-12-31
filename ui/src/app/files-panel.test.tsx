import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../request";
import type { EntityMetadata } from "./data-api";
import * as api from "./files-api";
import { FilesPanel, fileProblem } from "./files-panel";

vi.mock("./files-api", async (load) => ({
  ...(await load<typeof import("./files-api")>()),
  listFiles: vi.fn(),
  uploadFile: vi.fn(),
  removeFile: vi.fn(),
  downloadFile: vi.fn(),
}));
const metadata = {
  files: [
    {
      field: "picture",
      max_size: 4,
      max_count: 1,
      content_types: ["image/png"],
    },
  ],
} as EntityMetadata;
beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.listFiles).mockResolvedValue([]);
});
afterEach(cleanup);

describe("FilesPanel", () => {
  it("explains revision conflicts", () => {
    expect(
      fileProblem(
        new ApiError(
          new Response(null, { status: 412 }),
          "Precondition Failed",
        ),
      ),
    ).toContain("record changed");
  });
  it("checks size and type before upload", async () => {
    render(
      <FilesPanel
        entity="posts"
        id="42"
        metadata={metadata}
        canUpdate
        revision={2}
        onChanged={vi.fn()}
      />,
    );
    const input = await screen.findByLabelText("Upload file");
    fireEvent.change(input, {
      target: {
        files: [new File(["12345"], "big.png", { type: "image/png" })],
      },
    });
    expect(await screen.findByText("Choose a file up to 4 B.")).toBeTruthy();
    fireEvent.change(input, {
      target: { files: [new File(["x"], "bad.txt", { type: "text/plain" })] },
    });
    expect(
      await screen.findByText("This file type is not allowed."),
    ).toBeTruthy();
    expect(api.uploadFile).not.toHaveBeenCalled();
  });
  it("requires confirmation before deleting", async () => {
    vi.mocked(api.listFiles).mockResolvedValue([
      {
        id: "f1",
        field: "picture",
        name: "cat.png",
        content_type: "image/png",
        size: 2,
        sha256: "x",
        created_at: "",
      },
    ]);
    const confirm = vi.spyOn(window, "confirm").mockReturnValue(false);
    render(
      <FilesPanel
        entity="posts"
        id="42"
        metadata={metadata}
        canUpdate
        revision={2}
        onChanged={vi.fn()}
      />,
    );
    fireEvent.click(await screen.findByRole("button", { name: "Delete" }));
    expect(confirm).toHaveBeenCalledWith("Delete “cat.png”?");
    expect(api.removeFile).not.toHaveBeenCalled();
    confirm.mockRestore();
  });
  it("hides mutation buttons without update permission and revokes download URLs", async () => {
    vi.mocked(api.listFiles).mockResolvedValue([
      {
        id: "f1",
        field: "picture",
        name: "cat.png",
        content_type: "image/png",
        size: 2,
        sha256: "x",
        created_at: "",
      },
    ]);
    vi.mocked(api.downloadFile).mockResolvedValue(new Blob(["x"]));
    const create = vi
      .spyOn(URL, "createObjectURL")
      .mockReturnValue("blob:test");
    const revoke = vi
      .spyOn(URL, "revokeObjectURL")
      .mockImplementation(() => {});
    render(
      <FilesPanel
        entity="posts"
        id="42"
        metadata={metadata}
        canUpdate={false}
        revision={2}
        onChanged={vi.fn()}
      />,
    );
    expect(await screen.findByText("cat.png · 2 B · image/png")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Delete" })).toBeNull();
    expect(screen.queryByLabelText("Upload file")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Download" }));
    await waitFor(() => expect(create).toHaveBeenCalled());
    await waitFor(() => expect(revoke).toHaveBeenCalledWith("blob:test"), {
      timeout: 12_000,
    });
    create.mockRestore();
    revoke.mockRestore();
  }, 15_000);
});
