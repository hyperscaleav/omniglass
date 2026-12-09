import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, waitFor } from "../testing/render";
import { Router, Route } from "@solidjs/router";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import InboxIndicator from "./InboxIndicator";
import { type Me } from "../lib/auth";
import { INBOX_PREFIX } from "../lib/inbox";
import { serve } from "../testing/server";

// The top bar's bell (#1355): the unread count from the inbox read, a link
// to the inbox, and nothing at all for a user without notification:read.
const viewer: Me = { user: { id: "u-1", kind: "person" }, person: { username: "ada" }, permissions: ["*:read", "notification:subscribe"], grants: [] };
const noInbox: Me = { user: { id: "u-2", kind: "person" }, person: { username: "bo" }, permissions: ["component:read"], grants: [] };

async function mount(me: Me, unread = 0) {
  const server = serve({ "/auth/me": me, "/auth/me/notifications": { notifications: [], unread } });
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={InboxIndicator} />
      </Router>
    </QueryClientProvider>
  ));
  await server.settle();
  return { qc, server };
}

describe("InboxIndicator", () => {
  afterEach(() => vi.restoreAllMocks());

  it("shows the unread count and links to the inbox", async () => {
    await mount(viewer, 3);
    const link = await screen.findByTestId("inbox-indicator");
    expect(link.getAttribute("href")).toBe("/inbox");
    expect(link.getAttribute("aria-label")).toBe("Inbox, 3 unread");
    expect(screen.getByTestId("inbox-unread").textContent).toBe("3");
  });

  it("shows the bell without a count when everything is read", async () => {
    await mount(viewer, 0);
    const link = await screen.findByTestId("inbox-indicator");
    expect(link.getAttribute("aria-label")).toBe("Inbox");
    expect(screen.queryByTestId("inbox-unread")).toBeNull();
  });

  it("caps a long count at 99+", async () => {
    await mount(viewer, 240);
    expect((await screen.findByTestId("inbox-unread")).textContent).toBe("99+");
  });

  it("renders nothing, and asks nothing, without notification:read", async () => {
    const { server } = await mount(noInbox);
    expect(screen.queryByTestId("inbox-indicator")).toBeNull();
    expect(server.callsTo("GET", "/auth/me/notifications")).toHaveLength(0);
  });

  it("follows a mark: invalidating the inbox prefix refetches the count", async () => {
    const { qc, server } = await mount(viewer, 5);
    expect((await screen.findByTestId("inbox-unread")).textContent).toBe("5");
    server.set("/auth/me/notifications", { notifications: [], unread: 1 });
    await qc.invalidateQueries({ queryKey: INBOX_PREFIX });
    await waitFor(() => expect(screen.getByTestId("inbox-unread").textContent).toBe("1"));
    const call = server.callsTo("GET", "/auth/me/notifications")[0];
    expect(call.query).toContain("unread=true");
  });
});
