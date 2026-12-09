import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import { RouteGuard } from "./RouteGuard";
import { ME_KEY, type Me } from "../lib/auth";
import Outposts from "../pages/Outposts";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const viewer: Me = { user: { id: "v", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], grants: [] };

function at(path: string, me: Me) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  qc.setQueryData([...ME_KEY], me);
  window.history.pushState({}, "", `/web${path}`);
  return render(() => (
    <QueryClientProvider client={qc}>
      <Router base="/web">
        <Route path="/" component={() => <div>home page</div>} />
        <Route path="*" component={() => <RouteGuard><div>real page</div></RouteGuard>} />
      </Router>
    </QueryClientProvider>
  ));
}

// A route the caller may not read says so (#2442) rather than bouncing to Home.
describe("RouteGuard", () => {
  it.each([
    ["/settings", "Settings", "settings:read"],
    ["/secrets", "Secrets", "secret:read"],
    ["/users", "Users", "user:read:admin"],
  ])("renders the denied face for %s, not Home", async (path, section, perm) => {
    at(path, viewer);
    expect(await screen.findByText(`You do not have access to ${section}`)).toBeTruthy();
    expect(screen.getByTestId("denied-needs").textContent).toContain(perm);
    expect(screen.queryByText("real page")).toBeNull();
    expect(screen.queryByText("home page")).toBeNull();
    expect(window.location.pathname).toBe(`/web${path}`);
  });

  it("renders the page for a person who holds the permission", async () => {
    at("/settings", { ...viewer, permissions: ["settings:read"] });
    expect(await screen.findByText("real page")).toBeTruthy();
  });

  // #3451: the outposts list is fleet-wide, so an outpost read held at some
  // locations gets the denied face, never the real page, and the page's list
  // request (which the server refuses) is never sent.
  describe("Outposts, a fleet-wide page", () => {
    const outposts = (me: Me) => {
      const fetched: string[] = [];
      vi.stubGlobal("fetch", vi.fn((input: RequestInfo | URL) => {
        fetched.push(input instanceof Request ? input.url : String(input));
        return Promise.resolve(new Response(JSON.stringify({ outposts: [] }), { status: 200, headers: { "content-type": "application/json" } }));
      }));
      const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
      qc.setQueryData([...ME_KEY], me);
      window.history.pushState({}, "", "/web/outposts");
      render(() => (
        <QueryClientProvider client={qc}>
          <Router base="/web">
            <Route path="/outposts" component={() => <RouteGuard><Outposts /></RouteGuard>} />
          </Router>
        </QueryClientProvider>
      ));
      return fetched;
    };

    it("is closed, with no list request, to an outpost read held at some locations", async () => {
      const fetched = outposts({ ...viewer, permissions: ["outpost:read"], fleet_permissions: [] });
      expect(await screen.findByText("You do not have access to Outposts")).toBeTruthy();
      expect(screen.getByTestId("denied-needs").textContent).toContain("held for the whole fleet");
      expect(fetched.filter((u) => u.includes("/outposts"))).toEqual([]);
    });

    it("opens, and lists, for an outpost read over the whole fleet", async () => {
      const fetched = outposts({ ...viewer, permissions: ["outpost:read"], fleet_permissions: ["outpost:read"] });
      await vi.waitFor(() => expect(fetched.some((u) => u.includes("/outposts"))).toBe(true));
      expect(screen.queryByText("You do not have access to Outposts")).toBeNull();
    });
  });
});
