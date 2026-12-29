// The widget types (#1831): each one, as a dashboard document's
// `type` writes it, with the component that draws it and the reader of its
// options. Static and in this repo: nothing is loaded at run time.
import type { Component } from "solid-js";
import { metricCardOptions, noOptions, timelineOptions } from "../../lib/widget_options";
import EventList from "./EventList";
import HealthWidget from "./HealthWidget";
import LogList from "./LogList";
import MetricCard from "./MetricCard";
import MetricChart from "./MetricChart";
import PropertyDistribution from "./PropertyDistribution";
import PropertyTimeline from "./PropertyTimeline";
import SparklineRow from "./SparklineRow";
import TimelineWidget from "./TimelineWidget";
import type { WidgetProps } from "./ViewWidget";

export type WidgetEntry<O> = {
  component: Component<WidgetProps<O>>;
  parseOptions: (raw: unknown) => O;
};

const entry = <O>(component: Component<WidgetProps<O>>, parseOptions: (raw: unknown) => O): WidgetEntry<O> => ({ component, parseOptions });

export const widgets = {
  "metric-chart": entry(MetricChart, noOptions),
  "sparkline-row": entry(SparklineRow, noOptions),
  "metric-card": entry(MetricCard, metricCardOptions),
  "property-distribution": entry(PropertyDistribution, noOptions),
  "property-timeline": entry(PropertyTimeline, noOptions),
  "event-list": entry(EventList, noOptions),
  "log-list": entry(LogList, noOptions),
  "health-timeline": entry(HealthWidget, noOptions),
  "timeline": entry(TimelineWidget, timelineOptions),
};

export type WidgetType = keyof typeof widgets;

// The options a widget type takes.
export type WidgetOptions<T extends WidgetType> = ReturnType<(typeof widgets)[T]["parseOptions"]>;

export function widgetFor(type: string): (typeof widgets)[WidgetType] | undefined {
  return Object.hasOwn(widgets, type) ? widgets[type as WidgetType] : undefined;
}
