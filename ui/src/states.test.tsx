import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ApiError, UnreachableError } from "./api";
import { ErrorState } from "./states";

afterEach(cleanup);

describe("ErrorState", () => {
  it("suggests a reload only when the server gave no answer", () => {
    const show = (error: unknown) => (
      <ErrorState title="Could not load" error={error} retry={() => {}} />
    );
    const { rerender } = render(show(new UnreachableError(new TypeError())));
    expect(screen.getByRole("alert").textContent).toContain("reload the page");
    rerender(show(new ApiError(new Response(null, { status: 500 }), "Oops")));
    expect(screen.getByRole("alert").textContent).not.toContain("reload");
  });
});
