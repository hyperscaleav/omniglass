import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";
import ReportedValues from "./ReportedValues";
import ReportedEvents from "./ReportedEvents";
import { DEFAULT_RANGE } from "../lib/time_range";

// What a service reported on others (#3739), on its Telemetry and Timeline
// tabs: a row per value, event or line naming the place it landed (linked), a
// count for what the reader may not view, and nothing at all when there is
// nothing to say.
const CODEC = uuidFor("codec-1");
const BOARDROOM = uuidFor("boardroom-a");
const T = "2026-12-17T10:00:00Z";

const value = { kind: "metric", key: "participant-count", label: "Participants", owner_kind: "component", owner: "Codec 1", owner_id: CODEC, ts: T, value: 7, unit: "people" };
const sysValue = { kind: "property", key: "meeting-active", owner_kind: "system", owner: "Boardroom A", owner_id: BOARDROOM, ts: T, value: "yes" };

describe("ReportedValues", () => {
  it("lists each value with a link to where it landed, and counts what the reader cannot see", async () => {
    const server = serve({ "/components/{name}/reported/values": { component: "ucc", values: [value, sysValue], total: 2, hidden: 12 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const rows = q.getAllByTestId("reported-value-row");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain("Participants");
    expect(rows[0].textContent).toContain("7 people");
    expect(rows[0].querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}$`));
    expect(rows[1].querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/systems/${BOARDROOM}$`));
    expect(q.getByTestId("reported-hidden").textContent).toBe("and 12 more you cannot see");
  });

  it("says which endpoint two rows of one key came through, and marks a value whose relationship ended", async () => {
    const twinA = { ...sysValue, endpoint: "https", value: "idle" };
    const twinB = { ...sysValue, endpoint: "webhook", value: "active" };
    const old = { ...value, key: "old-key", label: "Old", relationship_ended: true };
    const server = serve({ "/components/{name}/reported/values": { component: "ucc", values: [twinA, twinB, old], total: 3, hidden: 0 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    const rows = q.getAllByTestId("reported-value-row");
    expect(rows[0].textContent).toContain("via https");
    expect(rows[1].textContent).toContain("via webhook");
    expect(rows[2].textContent).not.toContain("via");
    expect(rows[2].textContent).toContain("relationship ended");
    expect(rows[0].textContent).not.toContain("relationship ended");
  });

  it("says only the count when every row is out of view", async () => {
    const server = serve({ "/components/{name}/reported/values": { component: "ucc", values: null, total: 0, hidden: 3 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    expect(q.queryByTestId("reported-value-row")).toBeNull();
    expect(q.getByTestId("reported-hidden").textContent).toBe("3 you cannot see");
  });

  it("draws nothing for a component that reported nothing on others", async () => {
    const server = serve({ "/components/{name}/reported/values": { component: "ucc", values: null, total: 0, hidden: 0 } });
    const q = render(() => <ReportedValues component="ucc" />);
    await server.settle();
    expect(q.queryByTestId("reported-values")).toBeNull();
  });
});

describe("ReportedEvents", () => {
  it("merges events and lines newest first, each linked to where it landed", async () => {
    const server = serve({
      "/components/{name}/reported/events": { component: "ucc", events: [{ key: "call-started", message: "Weekly sync", owner_kind: "system", owner: "Boardroom A", owner_id: BOARDROOM, ts: "2026-12-17T09:00:00Z" }], hidden: 1 },
      "/components/{name}/reported/logs": { component: "ucc", logs: [{ message: "codec rebooted", owner_kind: "component", owner: "Codec 1", owner_id: CODEC, ts: T }], hidden: 2 },
    });
    const q = render(() => <ReportedEvents component="ucc" range={DEFAULT_RANGE} />);
    await server.settle();
    const rows = q.getAllByTestId("reported-event-row");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain("codec rebooted");
    expect(rows[1].textContent).toContain("call-started: Weekly sync");
    expect(rows[0].querySelector("a")!.getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}$`));
    expect(q.getByTestId("reported-hidden").textContent).toBe("and 3 more you cannot see");
  });

  it("draws nothing when there is nothing", async () => {
    const server = serve({
      "/components/{name}/reported/events": { component: "ucc", events: null, hidden: 0 },
      "/components/{name}/reported/logs": { component: "ucc", logs: null, hidden: 0 },
    });
    const q = render(() => <ReportedEvents component="ucc" range={DEFAULT_RANGE} />);
    await server.settle();
    expect(q.queryByTestId("reported-events")).toBeNull();
  });
});

describe("ObservedByLink", () => {
  it("links the service when the reader may view it, names it when not, and draws nothing for a line the component reported itself", async () => {
    const { default: ObservedByLink } = await import("./ObservedByLink");
    const a = render(() => <ObservedByLink by={{ name: "ucc-platform", id: CODEC }} />);
    expect(a.getByTestId("observed-by").textContent).toBe("through ucc-platform");
    expect(a.getByRole("link").getAttribute("href")).toMatch(new RegExp(`/components/${CODEC}$`));
    a.unmount();
    const b = render(() => <ObservedByLink by={{ name: "ucc-platform" }} />);
    expect(b.queryByRole("link")).toBeNull();
    expect(b.getByTestId("observed-by").textContent).toBe("through ucc-platform");
    b.unmount();
    const c = render(() => <ObservedByLink />);
    expect(c.queryByTestId("observed-by")).toBeNull();
  });
});
