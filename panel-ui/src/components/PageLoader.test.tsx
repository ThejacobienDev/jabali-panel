import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PageLoader, PageLoaderScope } from "./PageLoader";

function advance(ms: number) {
  act(() => {
    vi.advanceTimersByTime(ms);
  });
}

describe("PageLoaderScope", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["performance", "setTimeout", "clearTimeout"] });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("holds the cloud for 2.6 seconds even when content is ready immediately", () => {
    render(<PageLoaderScope><main>Ready</main></PageLoaderScope>);
    const content = screen.getByText("Ready").parentElement;
    expect(content).toHaveAttribute("inert");

    advance(2599);
    expect(screen.getByRole("status")).toBeInTheDocument();

    advance(1);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(content).not.toHaveAttribute("inert");
  });

  it("keeps one cloud until all pending loads have finished", () => {
    const view = render(
      <PageLoaderScope>
        <PageLoader />
        <PageLoader />
      </PageLoaderScope>,
    );

    advance(3500);
    expect(screen.getAllByRole("status")).toHaveLength(1);
    view.rerender(<PageLoaderScope><PageLoader /></PageLoaderScope>);
    expect(screen.getByRole("status")).toBeInTheDocument();

    view.rerender(<PageLoaderScope><main>Ready</main></PageLoaderScope>);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("starts a new minimum duration when loading returns after navigation", () => {
    const view = render(<PageLoaderScope><main>Ready</main></PageLoaderScope>);
    advance(2600);
    view.rerender(<PageLoaderScope><PageLoader /></PageLoaderScope>);
    advance(400);
    view.rerender(<PageLoaderScope><main>Next page</main></PageLoaderScope>);

    advance(2199);
    expect(screen.getByRole("status")).toBeInTheDocument();
    advance(1);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });
});
