import { describe, it, expect } from "vitest";
import { render, within } from "../testing/render";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";
import ReportedValues from "./ReportedValues";
import ReportedEvents from "./ReportedEvents";
import { DEFAULT_RANGE } from "../lib/time_range";

// What a managing component reported on others (#3739), on its Telemetry and
// Timeline tabs: a row per value, event or line naming the place it landed
// (linked), no count of what the reader may not view, and nothing at all when
// there is nothing to say.
const CODEC = uuidFor("codec-1");
const BOARDROOM = uuidFor("boardroom-a");
const T = "2026-12-17T10:00:00Z";

const value = { kind: "metric", key: "participant-count", label: "Participants", owner_kind: "component", owner: "codec-1", owner_label: "Codec One", owner_id: CODEC, ts: T, observed_at: T, value: 7, unit: "people" };
const sysValue = { kind: "property", key: "meeting-active", owner_kind: "system", owner: "boardroom-a", owner_label: "Boardroom A", owner_id: BOARDROOM, ts: T, observed_at: T, value: "yes" };

// The lists a row's address comes from, as the Relationships panel reads them.
const SITE = uuidFor("site-1");
const lists = {
  "/components": { components: [{ id: CODEC, name: "codec-1", label: "Codec One", system_id: BOARDROOM }] },
  "/systems": { systems: [{ id: BOARDROOM, name: "boardroom-a", label: "Boardroom A", location_id: SITE }] },
  "/locations": { locations: [{ id: SITE, name: "hq", label: "Headquarters" }] },
};

describe("ReportedValues", () => {
  it("lists each value under the thing it landed on, linked, and says nothing of what the reader cannot see", async () => {
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [value, sysValue], total: 2 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const rows = q.getAllByTestId(/^key-row-/);
    expect(rows).toHaveLength(2);
    expect(rows[1].textContent).toContain("Participants");
    expect(rows[1].textContent).toMatch(/7\s*people/);
    const comp = q.getByTestId("reported-group-components");
    const sys = q.getByTestId("reported-group-systems");
    expect(comp.querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}$`));
    expect(sys.querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/systems/${BOARDROOM}$`));
    expect(q.queryByTestId("reported-hidden")).toBeNull();
    expect(q.container.textContent).not.toMatch(/cannot see|more you/);
  });

  it("names where a value landed by its label with the address beside it, never the internal name (#3739)", async () => {
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [value, sysValue], total: 2 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const comp = q.getByTestId("reported-group-components");
    const sys = q.getByTestId("reported-group-systems");
    expect(comp.textContent).toContain("Codec One");
    expect(sys.textContent).toContain("Boardroom A");
    expect(comp.textContent).not.toContain("codec-1");
    expect(sys.textContent).toContain("Headquarters");
    expect(sys.textContent).not.toContain("boardroom-a");
  });

  it("groups systems and components as the Relationships panel does, each under its heading", async () => {
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [value, sysValue], total: 2 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const sys = q.getByTestId("reported-group-systems");
    const comp = q.getByTestId("reported-group-components");
    expect(sys.textContent).toContain("Systems (1)");
    expect(sys.textContent).toContain("Boardroom A");
    expect(sys.textContent).not.toContain("Codec One");
    expect(comp.textContent).toContain("Components (1)");
    expect(comp.textContent).toContain("Codec One");
    expect(sys.compareDocumentPosition(comp) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("says when the managing component last observed a value as the owner's Telemetry does: Last observed, an age, from observed_at (#3739)", async () => {
    const at = new Date(Date.now() - 7_000).toISOString();
    const quiet = { ...sysValue, ts: "2020-01-01T00:00:00Z", observed_at: at };
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [quiet], total: 1 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    expect(q.getByRole("columnheader", { name: "Last observed" })).toBeTruthy();
    expect(q.queryByRole("columnheader", { name: "Last reported" })).toBeNull();
    const row = q.getAllByTestId(/^key-row-/)[0];
    expect(row.textContent).toMatch(/\d+s ago/);
    expect(row.textContent).not.toContain("2020");
  });

  it("keeps the rows of one thing together under that thing, one line per key with its rows folded", async () => {
    const per = (instance: string) => ({ ...sysValue, key: "peripheral-kind", label: "Peripheral Kind", instance, value: "camera" });
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [per("a"), per("b"), per("c"), value, sysValue], total: 5 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const sys = q.getByTestId("reported-group-systems");
    expect(sys.querySelectorAll("[data-testid^=key-row-]")).toHaveLength(2);
    expect(within(sys).getByTestId("instance-tag").textContent).toBe("3 instances");
    expect(sys.textContent).not.toContain("(a)");
    expect(sys.querySelectorAll("a")).toHaveLength(1);
  });

  it("says which endpoint two rows of one key came through, and marks a value whose relationship ended", async () => {
    const twinA = { ...sysValue, endpoint: "https", value: "idle" };
    const twinB = { ...sysValue, endpoint: "webhook", value: "active" };
    const old = { ...value, key: "old-key", label: "Old", relationship_ended: true };
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: [twinA, twinB, old], total: 3 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const rows = q.getAllByTestId(/^key-row-/);
    expect(rows[0].textContent).toContain("via https");
    expect(rows[1].textContent).toContain("via webhook");
    expect(rows[2].textContent).not.toContain("via");
    expect(rows[2].textContent).toContain("relationship ended");
    expect(rows[0].textContent).not.toContain("relationship ended");
  });

  it("draws nothing for a component that reported nothing on others", async () => {
    const server = serve({ ...lists, "/components/{name}/reported/values": { component: "ucc", values: null, total: 0 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    expect(q.queryByTestId("reported-values")).toBeNull();
  });
});

describe("ReportedEvents", () => {
  it("merges events and lines newest first, each linked to where it landed", async () => {
    const server = serve({
      ...lists,
      "/components/{name}/reported/events": { component: "ucc", events: [{ key: "call-started", message: "Weekly sync", owner_kind: "system", owner: "boardroom-a", owner_label: "Boardroom A", owner_id: BOARDROOM, ts: "2026-12-17T09:00:00Z" }] },
      "/components/{name}/reported/logs": { component: "ucc", logs: [{ message: "codec rebooted", owner_kind: "component", owner: "codec-1", owner_label: "Codec One", owner_id: CODEC, ts: T }] },
    });
    const q = render(() => <ReportedEvents component="ucc" range={DEFAULT_RANGE} />);
    await server.settle();
    const rows = q.getAllByTestId("reported-event-row");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain("codec rebooted");
    expect(rows[1].textContent).toContain("call-started: Weekly sync");
    expect(rows[0].querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}$`));
    expect(q.container.textContent).not.toMatch(/cannot see/);
  });

  it("says when the lists stop at their limit, and counts nothing the reader cannot see (#3739)", async () => {
    const server = serve({
      ...lists,
      "/components/{name}/reported/events": { component: "ucc", events: [{ key: "call-started", owner_kind: "system", owner: "boardroom-a", owner_label: "Boardroom A", owner_id: BOARDROOM, ts: T }], more: true },
      "/components/{name}/reported/logs": { component: "ucc", logs: null, more: false },
    });
    const q = render(() => <ReportedEvents component="ucc" range={DEFAULT_RANGE} />);
    await server.settle();
    expect(q.getByTestId("reported-more").textContent).toBe("Only the newest events are shown. Narrow the time range to see more.");
    expect(q.container.textContent).not.toMatch(/cannot see|1000/);
  });

  it("draws nothing when there is nothing", async () => {
    const server = serve({
      ...lists,
      "/components/{name}/reported/events": { component: "ucc", events: null },
      "/components/{name}/reported/logs": { component: "ucc", logs: null },
    });
    const q = render(() => <ReportedEvents component="ucc" range={DEFAULT_RANGE} />);
    await server.settle();
    expect(q.queryByTestId("reported-events")).toBeNull();
  });
});

describe("UpstreamLink", () => {
  it("names the component in the words of the relationship it came through, linked when the reader may view it, plain when not, and nothing for a line the component reported itself", async () => {
    const { default: UpstreamLink } = await import("./UpstreamLink");
    const a = render(() => <UpstreamLink of={{ managed_by: { name: "ucc-platform", label: "UCC Platform", id: CODEC } }} />);
    expect(a.getByTestId("upstream-link").textContent).toBe("managed by UCC Platform");
    expect(a.getByRole("link").getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}\\?tab=relationships$`));
    a.unmount();
    const b = render(() => <UpstreamLink of={{ managed_by: { name: "ucc-platform" } }} />);
    expect(b.queryByRole("link")).toBeNull();
    expect(b.getByTestId("upstream-link").textContent).toBe("managed by ucc-platform");
    b.unmount();
    const s = render(() => <UpstreamLink of={{ scheduled_by: { name: "booking-calendar", label: "Booking Calendar" } }} />);
    expect(s.getByTestId("upstream-link").textContent).toBe("scheduled by Booking Calendar");
    s.unmount();
    const c = render(() => <UpstreamLink of={{}} />);
    expect(c.queryByTestId("upstream-link")).toBeNull();
  });
});
