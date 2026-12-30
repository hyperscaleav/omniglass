import { describe, expect, it } from "vitest";
import { FEED_DEFAULT, feedView, foldFeed, initFeed } from "./occurrence_feed";
import type { ViewBinding, ViewResult } from "./binding";
import { uuidFor } from "./testids";

const t0 = Date.parse("2026-01-01T10:00:00Z");
const at = (s: number) => new Date(t0 + s * 1000).toISOString();
const AMP = uuidFor("amp");
const DISPLAY = uuidFor("display");
const entities = [
  { id: AMP, name: "amp", kind: "component" },
  { id: DISPLAY, name: "display", kind: "component" },
];
const b: ViewBinding = { primitive: "log", kind: "component", refs: ["amp", "display"], window_seconds: 600 };
const line = (id: number, s: number, over: Record<string, unknown> = {}) => ({ entity: AMP, id, ts: at(s), received_at: at(s), message: `line ${id}`, severity: "error", ...over });
const result = (over: Partial<ViewResult> = {}): ViewResult => ({ cursor: "b.1", covered_from: at(-3600), from: at(-600), to: at(0), entities, logs: [line(2, -10), line(1, -20)], ...over });

describe("the occurrence feed", () => {
  it("shapes a log binding's lines, newest first, naming the owner when it spans several", () => {
    const v = feedView(b, initFeed(b, result()), t0);
    expect(v.rows.map((r) => [r.id, r.message, r.owner, r.badge])).toEqual([
      ["l:2", "line 2", "amp", "error"],
      ["l:1", "line 1", "amp", "error"],
    ]);
    const one = feedView(b, initFeed(b, result({ entities: [entities[0]] })), t0);
    expect(one.rows[0].owner).toBeUndefined();
  });

  it("orders lines by when they arrived, the order the read pages in", () => {
    const s = foldFeed(b, initFeed(b, result()), { binding: 0, logs: [line(3, -500, { received_at: at(1) })] });
    expect(feedView(b, s, t0).rows.map((r) => r.id)).toEqual(["l:3", "l:2", "l:1"]);
  });

  it("caps what it holds under a burst, keeping the newest and saying there is more", () => {
    const rows = Array.from({ length: 1000 }, (_, i) => line(10 + i, i / 1000));
    const s = foldFeed(b, initFeed(b, result()), { binding: 0, logs: rows });
    const v = feedView(b, s, t0 + 1000);
    expect(v.rows).toHaveLength(FEED_DEFAULT);
    expect(v.rows[0].id).toBe("l:1009");
    expect(v.more).toBe(true);
    const five = feedView({ ...b, limit: 5 }, foldFeed({ ...b, limit: 5 }, initFeed(b, result()), { binding: 0, logs: rows }), t0 + 1000);
    expect(five.rows).toHaveLength(5);
  });

  it("says there is more when the history had a next page", () => {
    expect(feedView(b, initFeed(b, result({ next_page: "x" })), t0).more).toBe(true);
    expect(feedView(b, initFeed(b, result()), t0).more).toBe(false);
  });

  it("keeps a row's object through a live fold, so an open detail stays open", () => {
    const s = initFeed(b, result());
    const next = foldFeed(b, s, { binding: 0, logs: [line(3, 1)] });
    expect(next.rows[1]).toBe(s.rows[0]);
  });

  it("drops a row the window has passed", () => {
    expect(feedView(b, initFeed(b, result()), t0 + 585_000).rows.map((r) => r.id)).toEqual(["l:2"]);
  });

  it("shapes an event: its key as the badge, its rule, and a component's alarm", () => {
    const events: ViewBinding = { primitive: "event", kind: "component", refs: ["amp"], window_seconds: 600 };
    const e = { entity: AMP, id: 7, ts: at(-5), key: "call-started", message: "Call up", origin: "derived", derived_by_rule: "call-rule", alarm_id: uuidFor("alarm"), source: "xapi", attributes: { n: 1 } };
    const [row] = feedView(events, initFeed(events, result({ logs: undefined, events: [e], entities: [entities[0]] })), t0).rows;
    expect(row).toMatchObject({ kind: "event", badge: "call-started", message: "Call up", source: "xapi", rule: { name: "call-rule" }, alarm: { id: e.alarm_id, component: AMP } });
    expect(row.id).toBe("e:7");
    const system: ViewBinding = { ...events, kind: "system" };
    expect(feedView(system, initFeed(system, result({ logs: undefined, events: [e] })), t0).rows[0].alarm).toBeUndefined();
  });
});
