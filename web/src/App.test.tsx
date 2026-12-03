import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { render, screen, cleanup, within } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import App from "./App";
import Page from "./components/Page";

// The page title reads once, in the top bar (#2575): a page wearing the <Page> header feeds it its title, so the
// top bar renders it as the one h1 with the hint beside it. A route with
// no <Page> header gets its label as the same h1.

beforeEach(() => {
  window.history.pushState({}, "", "/roles");
  vi.spyOn(globalThis, "fetch").mockImplementation(async () => new Response(JSON.stringify({ items: [] }), { headers: { "Content-Type": "application/json" } }));
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function shell(body: () => any) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router root={App}>
        <Route path="*" component={body} />
      </Router>
    </QueryClientProvider>
  ));
}

describe("the page title is not repeated in the top bar", () => {
  it("shows the title once, as the one h1 in the top bar, for a route with a Page header", () => {
    shell(() => <Page route="/roles"><p>body</p></Page>);
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    const bar = screen.getByRole("banner");
    expect(within(bar).getByRole("heading", { level: 1 }).textContent).toBe("Roles");
    expect(within(bar).getByText(/Admin/)).toBeTruthy();
    expect(within(bar).getByText(/built-in/i)).toBeTruthy();
    expect(within(bar).getByRole("button", { name: "Search and jump" })).toBeTruthy();
  });

  it("keeps the title in the top bar for a route with no Page header", () => {
    shell(() => <p>bare</p>);
    expect(screen.getAllByRole("heading", { level: 1 })).toHaveLength(1);
    expect(within(screen.getByRole("banner")).getByRole("heading", { level: 1 }).textContent).toBe("Roles");
  });
});

// The shell has one phone breakpoint (#1879): below it the rail is not a column
// beside the page (it squeezed the main area to ~150px at 390px wide) but a
// drawer the top bar opens, so the page body gets the viewport. jsdom has no
// layout, so this pins the structure; web/e2e/phone-shell.spec.ts measures it.
function stubMedia(phone: boolean) {
  vi.stubGlobal("matchMedia", (q: string) => ({
    matches: phone && q.includes("max-width"),
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  }));
}

describe("the nav rail at a phone width", () => {
  beforeEach(() => {
    // A real caller, so the rail and the palette have permissions to read.
    const me = { user: { id: "u-me", kind: "person" }, person: { username: "ada", label: "Ada" }, permissions: [">"], grants: [] };
    vi.mocked(globalThis.fetch).mockImplementation(async () => new Response(JSON.stringify(me), { headers: { "Content-Type": "application/json" } }));
  });
  afterEach(() => vi.unstubAllGlobals());

  it("leaves the page: no inline rail, a top bar button opens it as a drawer", async () => {
    stubMedia(true);
    shell(() => <p>bare</p>);
    expect(document.querySelector("[data-app-shell] > aside")).toBeNull();
    const open = within(screen.getByRole("banner")).getByRole("button", { name: "Open navigation" });
    open.click();
    const drawer = await screen.findByRole("dialog", { name: "Navigation" });
    expect(within(drawer).getByRole("link", { name: "Home" })).toBeTruthy();
    expect(within(drawer).getByRole("button", { name: "Close navigation" })).toBeTruthy();
  });

  it("stays a column beside the page at desktop width, with no open button", () => {
    stubMedia(false);
    shell(() => <p>bare</p>);
    expect(document.querySelector("[data-app-shell] > aside")).not.toBeNull();
    expect(within(screen.getByRole("banner")).queryByRole("button", { name: "Open navigation" })).toBeNull();
  });
});
