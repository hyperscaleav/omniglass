import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, waitFor } from "@solidjs/testing-library";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { MemoryRouter, Route } from "@solidjs/router";

vi.mock("../api/client", () => ({
  api: { GET: vi.fn(async () => ({ data: { bootstrapped: true, lab: true } })) },
}));

import AppRoot from "./AppRoot";

afterEach(cleanup);

// The lab banner is the topmost element on every screen (#2275): above the
// login card and above a signed-in shell's top bar alike.
describe("AppRoot", () => {
  const mount = (screen: () => any) =>
    render(() => (
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter root={AppRoot}>
          <Route path="/" component={screen} />
        </MemoryRouter>
      </QueryClientProvider>
    ));

  it.each([
    ["login", () => <div data-testid="screen">login card</div>],
    ["a signed-in route", () => <header data-testid="screen">top bar</header>],
  ])("puts the banner above %s", async (_n, screen) => {
    const { findByTestId, getByTestId } = mount(screen);
    const banner = await findByTestId("lab-banner");
    const first = banner.closest("[data-app-root]")!.firstElementChild;
    expect(first).toBe(banner);
    expect(banner.compareDocumentPosition(getByTestId("screen")) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  // The lab banner is the one thing that moved the shell after its first paint
  // (#1973): 24 px added above a screen already drawn, a layout shift on every
  // page of a lab. The screen waits for the status answer, so the banner and the
  // screen arrive in one frame.
  it("holds the screen until the status settles, then shows both together", async () => {
    let release: (v: unknown) => void = () => {};
    const { api } = await import("../api/client");
    vi.mocked(api.GET).mockImplementationOnce(() => new Promise((r) => (release = r)) as never);
    const { queryByTestId, findByTestId } = mount(() => <div data-testid="screen">screen</div>);
    await new Promise((r) => setTimeout(r, 20));
    expect(queryByTestId("screen")).toBeNull();
    release({ data: { bootstrapped: true, lab: true } });
    const banner = await findByTestId("lab-banner");
    expect(queryByTestId("screen")).not.toBeNull();
    expect(banner.closest("[data-app-root]")).toBeTruthy();
  });

  // A showcase is the same lab rendered as a real install (#3225): no banner.
  // The screen still waits on the status, so it is not drawn and then changed.
  it.each([
    ["a showcase", { bootstrapped: true, lab: true, presentation: "showcase" }, false],
    ["a lab that names its presentation", { bootstrapped: true, lab: true, presentation: "lab" }, true],
  ])("%s: banner shown is %s", async (_n, body, banner) => {
    const { api } = await import("../api/client");
    vi.mocked(api.GET).mockImplementationOnce(async () => ({ data: body }) as never);
    const { findByTestId, queryByTestId } = mount(() => <div data-testid="screen">screen</div>);
    expect(await findByTestId("screen")).toBeTruthy();
    if (banner) expect(await findByTestId("lab-banner")).toBeTruthy();
    else expect(queryByTestId("lab-banner")).toBeNull();
  });

  it("renders the screen bare when the status read fails", async () => {
    const { api } = await import("../api/client");
    vi.mocked(api.GET).mockImplementationOnce(async () => ({ error: { title: "no" } }) as never);
    const { findByTestId, queryByTestId } = mount(() => <div data-testid="screen">screen</div>);
    expect(await findByTestId("screen")).toBeTruthy();
    expect(queryByTestId("lab-banner")).toBeNull();
  });

  it("renders the screen bare when the status read throws", async () => {
    const { api } = await import("../api/client");
    vi.mocked(api.GET).mockImplementationOnce(async () => {
      throw new Error("network down");
    });
    const { findByTestId, queryByTestId } = mount(() => <div data-testid="screen">screen</div>);
    expect(await findByTestId("screen", {}, { timeout: 1000 })).toBeTruthy();
    expect(queryByTestId("lab-banner")).toBeNull();
  });

  it("renders the banner once", async () => {
    const { findAllByTestId } = mount(() => <div />);
    await waitFor(async () => expect((await findAllByTestId("lab-banner")).length).toBe(1));
  });
});
