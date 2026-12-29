import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, waitFor } from "../../testing/render";
import { at, result, widgetServer, AMP } from "../../testing/widget_server";
import type { ViewBinding } from "../../lib/binding";
import { timelineOptions } from "../../lib/widget_options";
import TimelineWidget from "./TimelineWidget";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const binding: ViewBinding = { primitive: "metric", kind: "component", refs: ["amp"], keys: ["temp"], window_seconds: 600 };
const options = timelineOptions({ overlays: [{ primitive: "property", keys: ["input"] }, { primitive: "event" }] });
const entities = [{ id: AMP, name: "amp", kind: "component" as const }];

// One fake answers every layer: each reads its own primitive out of it.
const history = () =>
  result({
    entities,
    metric: [{ entity: AMP, key: "temp", instance: "", buckets: [{ ts: at(-300), count: 1, min: 40, max: 40, avg: 40, last: 40 }] }],
    property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: at(-100), value: "usbc" }] }],
    events: [{ entity: AMP, id: 1, ts: at(-60), key: "call-started", message: "event 1", origin: "caught" }],
  });

describe("TimelineWidget", () => {
  it("draws a metric line, property bands and event markers on one axis", async () => {
    const s = widgetServer(history);
    const r = render(() => <TimelineWidget binding={binding} options={options} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("timeline-lane")).toHaveLength(3));
    expect(r.getAllByTestId("timeline-axis")).toHaveLength(1);
    expect(r.getAllByTestId("timeline-lane").map((l) => l.getAttribute("data-primitive"))).toEqual(["metric", "property", "event"]);
    const read = s.runs.map((x) => (x as { bindings: ViewBinding[] }).bindings[0]);
    // Every layer reads the widget's own entities and range; a metric in buckets.
    // A lane says which property it is, even when it reads only one.
    expect(r.getAllByTestId("timeline-lane")[1].getAttribute("aria-label")).toBe("amp · Input");
    // The axis sits above the lanes, so an opened list never splits it from them.
    const axisFirst = r.getByTestId("timeline-axis").compareDocumentPosition(r.getAllByTestId("timeline-lane")[0]);
    expect(axisFirst & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(read).toEqual([
      { ...binding, step_seconds: 5 },
      { primitive: "property", kind: "component", refs: ["amp"], keys: ["input"], window_seconds: 600 },
      { primitive: "event", kind: "component", refs: ["amp"], window_seconds: 600, limit: 1000 },
    ]);
  });

  it("opens the events behind a marker as occurrence rows", async () => {
    const s = widgetServer(history);
    const r = render(() => <TimelineWidget binding={binding} options={options} hub={s.hub} />);
    const marker = await waitFor(() => r.getByRole("button", { name: /call-started/ }));
    fireEvent.click(marker);
    await waitFor(() => expect(r.getByTestId("occurrence-message").textContent).toBe("event 1"));
  });

  it("appends a live event to its lane", async () => {
    const s = widgetServer(history);
    const r = render(() => <TimelineWidget binding={{ ...binding, primitive: "event", keys: undefined }} options={timelineOptions({})} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByRole("button")).toHaveLength(1));
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ events: [{ entity: AMP, id: 2, ts: at(-400), key: "call-ended", message: "event 2", origin: "caught" }] });
    await waitFor(() => expect(r.getAllByRole("button")).toHaveLength(2));
  });

  it("says it cannot show an entity the reader cannot see", async () => {
    const s = widgetServer(() => ({ status: 404, detail: "not found" }));
    const r = render(() => <TimelineWidget binding={binding} options={timelineOptions({})} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toContain("You can't see this"));
  });

  it("reads options it cannot use as no overlays", () => {
    expect(timelineOptions({ overlays: [{ primitive: "log" }, { primitive: "metric" }, 3, { primitive: "property", keys: [1, "input"] }] })).toEqual({
      overlays: [{ primitive: "property", keys: ["input"] }],
    });
    expect(timelineOptions(null)).toEqual({ overlays: [] });
  });
});
