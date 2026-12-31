import { describe, it, expect, afterEach } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import Inbox from "./Inbox";
import { type Me } from "../lib/auth";
import { type Inbox as InboxRead, type InboxEntry } from "../lib/inbox";
import { reply, serve, type Table, type Req } from "../testing/server";
import { fmtTime } from "../lib/format";
import { ago, freezeClock } from "../testing/clock";

// The clock stands still (#3499), so every age below is exact.
freezeClock();

// The console inbox (#1355). A fake API server answers the inbox reads (the list,
// the unread-only list and the unread count); a test adds the writes it drives
// and the answers they change.
const viewer: Me = { user: { id: "u-1", kind: "person" }, person: { username: "ada" }, permissions: ["*:read", "notification:subscribe"], grants: [] };
const readOnly: Me = { user: { id: "u-2", kind: "person" }, person: { username: "bo" }, permissions: ["*:read"], grants: [] };
const noInbox: Me = { user: { id: "u-3", kind: "person" }, person: { username: "cy" }, permissions: ["component:read"], grants: [] };

function entry(over: Partial<InboxEntry>): InboxEntry {
  return {
    id: "n-1", alarm: "a-1", component: "hq-boardroom-dsp", component_id: "c-dsp", transition: "raised", action_rule: "hq-outages",
    notification_type: "alarm-raised", target: "ada", channel: "inbox", recipient: "ada", subject: "Outage: hq-boardroom-dsp",
    text: "The DSP stopped answering.", status: "sent", attempts: 1, created_at: ago(120_000),
    ...over,
  } as InboxEntry;
}

const unreadOne = entry({ id: "n-1" });
const readOne = entry({ id: "n-2", subject: "Cleared: hq-lobby-display", component: "hq-lobby-display", component_id: "c-lobby", transition: "cleared", read_at: ago(0) });

const NOTIFICATIONS = "/auth/me/notifications";
const readNow = (e: InboxEntry): InboxEntry => ({ ...e, read_at: ago(0) });

// What the inbox reads answer. The unread count asks for one entry, the unread
// list asks unread=true, and the page's list asks for neither.
function inboxReads(all: InboxRead, unread?: InboxRead) {
  return (req: { query: URLSearchParams }) => {
    if (req.query.get("limit") === "1") return { notifications: [], unread: all.unread };
    if (req.query.get("unread") === "true") return unread ?? { notifications: all.notifications.filter((n) => !n.read_at), unread: all.unread };
    return all;
  };
}

async function mount(opts: { me?: Me; all?: InboxRead; unread?: InboxRead; routes?: Table } = {}) {
  const server = serve({
    "/auth/me": opts.me ?? viewer,
    [NOTIFICATIONS]: inboxReads(opts.all ?? { notifications: [], unread: 0 }, opts.unread),
    ...opts.routes,
  });
  window.history.pushState({}, "", "/inbox");
  renderRoutes([
    { path: "/inbox", component: Inbox },
    { path: "/profile/subscriptions", component: () => <div data-testid="subscriptions-page" /> },
    { path: "/components/:id", component: () => <div data-testid="component-page" /> },
  ]);
  await server.settle();
  return server;
}

describe("Inbox", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  it("lists entries newest first, unread apart from read, each linking to its component", async () => {
    await mount({ all: { notifications: [unreadOne, readOne], unread: 1 } });
    const rows = await screen.findAllByTestId("inbox-entry");
    expect(rows).toHaveLength(2);
    expect(rows[0].dataset.unread).toBe("true");
    expect(rows[1].dataset.unread).toBe("false");
    expect(within(rows[0]).getByText("Outage: hq-boardroom-dsp")).toBeTruthy();
    expect(within(rows[0]).getByText("raised")).toBeTruthy();
    expect(within(rows[0]).getByText("2m ago")).toBeTruthy();
    expect(within(rows[0]).getByText("hq-boardroom-dsp").closest("a")!.getAttribute("href")).toBe("/components/c-dsp?tab=timeline");
    // Only the unread entry offers Mark read.
    expect(within(rows[0]).getByRole("button", { name: /Mark read/ })).toBeTruthy();
    expect(within(rows[1]).queryByRole("button", { name: /Mark read/ })).toBeNull();
    expect(screen.getByTestId("inbox-unread-count").textContent).toBe("1");
  });

  it("says when the alarm was raised and cleared in the reader's own time", async () => {
    const [raised_at, cleared_at] = [ago(3_600_000), ago(120_000)];
    await mount({
      all: { notifications: [entry({ id: "n-3", raised_at }), entry({ id: "n-4", transition: "cleared", raised_at, cleared_at }), entry({ id: "n-5" })], unread: 3 },
    });
    const [raised, cleared, none] = await screen.findAllByTestId("inbox-entry");
    expect(within(raised).getByTestId("inbox-entry-times").textContent).toBe(`Raised ${fmtTime(raised_at)}`);
    expect(within(cleared).getByTestId("inbox-entry-times").textContent).toBe(`Raised ${fmtTime(raised_at)}, cleared ${fmtTime(cleared_at)}`);
    expect(within(none).queryByTestId("inbox-entry-times")).toBeNull();
  });

  it("names a system alarm's system and links to it", async () => {
    const sys = entry({ id: "n-3", component: "", component_id: "", system: "hq-signage", system_id: "s-signage" });
    await mount({ all: { notifications: [sys], unread: 1 } });
    const meta = within((await screen.findAllByTestId("inbox-entry"))[0]).getByTestId("inbox-entry-meta");
    expect(within(meta).getByText("hq-signage").closest("a")!.getAttribute("href")).toBe("/systems/s-signage");
  });

  // A caused alarm's message ends by naming the cause (#4510). The message is
  // cut short, and the cause is drawn outside the cut, once.
  it("cuts a long message short and still shows the cause named at its end", async () => {
    const text = "one\ntwo\nthree\nfour\nfive\nsix\nseven\n\nCaused by switch-1.";
    await mount({ all: { notifications: [entry({ text })], unread: 1 } });
    const message = screen.getByTestId("inbox-entry-text");
    expect(message.textContent).toBe("one\ntwo\nthree\nfour\nfive\nsix\nseven");
    expect(message.className).toContain("line-clamp-2");
    const cause = screen.getByTestId("inbox-entry-cause");
    expect(cause.textContent).toBe("Caused by switch-1.");
    expect(cause.className).not.toContain("line-clamp");
  });

  it("marks one entry read and refreshes the list", async () => {
    let marked = "";
    let done = false;
    const before: InboxRead = { notifications: [unreadOne, readOne], unread: 1 };
    const after: InboxRead = { notifications: [readNow(unreadOne), readOne], unread: 0 };
    const reads = (req: { query: URLSearchParams }) => inboxReads(done ? after : before)(req);
    await mount({
      all: before,
      routes: {
        [NOTIFICATIONS]: reads,
        "POST /auth/me/notifications/{id}:markRead": (req: Req) => {
          marked = req.path;
          done = true;
          return readNow(unreadOne);
        },
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: /Mark read: Outage/ }));
    await waitFor(() => expect(marked).toContain("/auth/me/notifications/n-1:markRead"));
    await waitFor(() => expect(screen.getAllByTestId("inbox-entry")[0].dataset.unread).toBe("false"));
    expect(screen.getByTestId("inbox-unread-count").textContent).toBe("0");
  });

  it("marks an entry read when its component is opened", async () => {
    let marked = "";
    await mount({
      all: { notifications: [unreadOne, readOne], unread: 1 },
      routes: {
        "POST /auth/me/notifications/{id}:markRead": (req: Req) => {
          marked = req.path;
          return readNow(unreadOne);
        },
      },
    });
    const rows = await screen.findAllByTestId("inbox-entry");
    fireEvent.click(within(rows[0]).getByText("hq-boardroom-dsp"));
    await waitFor(() => expect(marked).toContain("/auth/me/notifications/n-1:markRead"));
  });

  it("marks everything read", async () => {
    let all = false;
    const before: InboxRead = { notifications: [unreadOne, readOne], unread: 1 };
    const after: InboxRead = { notifications: [readNow(unreadOne), readOne], unread: 0 };
    await mount({
      all: before,
      routes: {
        [NOTIFICATIONS]: (req: { query: URLSearchParams }) => inboxReads(all ? after : before)(req),
        "POST /auth/me/notifications:markAllRead": () => {
          all = true;
          return { marked: 1 };
        },
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Mark all read" }));
    await waitFor(() => expect(all).toBe(true));
    await waitFor(() => expect(screen.getAllByTestId("inbox-entry").every((r) => r.dataset.unread === "false")).toBe(true));
    expect((screen.getByRole("button", { name: "Mark all read" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("does not say marking failed when it got no answer (#4212)", async () => {
    await mount({
      all: { notifications: [unreadOne], unread: 1 },
      routes: { "POST /auth/me/notifications:markAllRead": () => Promise.reject(new TypeError("Failed to fetch")) },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Mark all read" }));
    await waitFor(() =>
      expect(screen.getByRole("alert").textContent).toBe("The server could not be reached. This may or may not have been saved. Check before you try again."),
    );
  });

  it("filters to the unread entries", async () => {
    await mount({ all: { notifications: [unreadOne, readOne], unread: 1 }, unread: { notifications: [unreadOne], unread: 1 } });
    expect(await screen.findAllByTestId("inbox-entry")).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Unread only" }));
    await waitFor(() => expect(screen.getAllByTestId("inbox-entry")).toHaveLength(1));
    expect(screen.getByRole("button", { name: "Unread only" }).getAttribute("aria-pressed")).toBe("true");
  });

  it("says when nothing is unread, and offers everything back", async () => {
    await mount({ all: { notifications: [readOne], unread: 0 }, unread: { notifications: [], unread: 0 } });
    fireEvent.click(await screen.findByRole("button", { name: "Unread only" }));
    expect(await screen.findByTestId("inbox-caught-up")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Show everything" }));
    await waitFor(() => expect(screen.getAllByTestId("inbox-entry")).toHaveLength(1));
  });

  it("teaches the empty inbox: the two ways in, and the way to subscribe", async () => {
    await mount({ all: { notifications: [], unread: 0 } });
    const empty = await screen.findByTestId("inbox-empty");
    expect(within(empty).getByRole("button", { name: "A group notification" })).toBeTruthy();
    expect(within(empty).getByRole("button", { name: "Your own subscription" })).toBeTruthy();
    fireEvent.click(within(empty).getByRole("button", { name: "Subscribe to alarms" }));
    expect(await screen.findByTestId("subscriptions-page")).toBeTruthy();
  });

  it("offers no subscribe to a person without notification:subscribe", async () => {
    await mount({ me: readOnly, all: { notifications: [], unread: 0 } });
    const empty = await screen.findByTestId("inbox-empty");
    expect(within(empty).queryByRole("button", { name: "Subscribe to alarms" })).toBeNull();
  });

  it("alerts on a failed read and retries", async () => {
    let calls = 0;
    await mount({
      routes: {
        [NOTIFICATIONS]: (req: { query: URLSearchParams }) => {
          if (req.query.get("limit") === "1") return { notifications: [], unread: 1 };
          calls++;
          return calls === 1 ? reply({ status: 500, detail: "the database is away" }, 500) : { notifications: [unreadOne], unread: 1 };
        },
      },
    });
    const alert = await screen.findByTestId("inbox-error");
    expect(alert.textContent).toContain("the database is away");
    fireEvent.click(within(alert).getByRole("button", { name: "Retry" }));
    expect(await screen.findAllByTestId("inbox-entry")).toHaveLength(1);
  });

  it("says so, and asks nothing, without notification:read", async () => {
    const server = await mount({ me: noInbox });
    expect(await screen.findByTestId("inbox-denied")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Mark all read" })).toBeNull();
    expect(server.calls.filter((c) => c.path !== "/auth/me")).toEqual([]);
  });
});
