import { describe, expect, it } from "vitest";
import { widgetFor, widgets } from "./widget_types";

describe("the widget types", () => {
  it("names each widget type as a dashboard document writes it", () => {
    expect(Object.keys(widgets)).toEqual(["metric-chart", "sparkline-row", "metric-card", "property-distribution", "property-timeline", "event-list", "log-list", "health-timeline", "timeline"]);
    for (const type of Object.keys(widgets)) expect(type).toMatch(/^[a-z0-9][a-z0-9-]*$/);
  });

  it("gives each type its component and reads its options", () => {
    for (const w of Object.values(widgets)) expect(typeof w.component).toBe("function");
    expect(widgets["metric-card"].parseOptions({ sparkline: true })).toEqual({ sparkline: true, thresholds: [] });
    expect(widgets["metric-chart"].parseOptions({ anything: 1 })).toEqual({});
  });

  it("answers nothing for a type it does not know, a name every object has included", () => {
    expect(widgetFor("gauge")).toBeUndefined();
    expect(widgetFor("constructor")).toBeUndefined();
    expect(widgetFor("metric-card")).toBe(widgets["metric-card"]);
  });
});
