import { createMemoryHistory, RouterProvider } from "@tanstack/react-router";
import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { createAppRouter } from "./router";

describe("application router", () => {
  it("shows the home heading", async () => {
    const router = createAppRouter(
      createMemoryHistory({ initialEntries: ["/"] }),
    );

    render(<RouterProvider router={router} />);

    expect(
      await screen.findByRole("heading", { name: "Entitybase console" }),
    ).toBeTruthy();
  });

  it("shows not found for an unknown path", async () => {
    const router = createAppRouter(
      createMemoryHistory({ initialEntries: ["/unknown"] }),
    );

    render(<RouterProvider router={router} />);

    expect(
      await screen.findByRole("heading", { name: "Page not found" }),
    ).toBeTruthy();
    expect(screen.getByRole("link", { name: "Go to home" })).toBeTruthy();
  });
});
