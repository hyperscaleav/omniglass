// The widget types (#1831): each one, as a dashboard document's
// `type` writes it, with the component that draws it and the reader of its
// options. Static and in this repo: nothing is loaded at run time.
import type { Component } from "solid-js";
import { metricCardOptions, noOptions } from "../../lib/widget_options";
import MetricCard from "./MetricCard";
import MetricChart from "./MetricChart";
import type { WidgetProps } from "./MetricWidget";
import SparklineRow from "./SparklineRow";

export type WidgetEntry<O> = {
  component: Component<WidgetProps<O>>;
  parseOptions: (raw: unknown) => O;
};

const entry = <O>(component: Component<WidgetProps<O>>, parseOptions: (raw: unknown) => O): WidgetEntry<O> => ({ component, parseOptions });

export const widgets = {
  "metric-chart": entry(MetricChart, noOptions),
  "sparkline-row": entry(SparklineRow, noOptions),
  "metric-card": entry(MetricCard, metricCardOptions),
};

export type WidgetType = keyof typeof widgets;

// The options a widget type takes.
export type WidgetOptions<T extends WidgetType> = ReturnType<(typeof widgets)[T]["parseOptions"]>;

export function widgetFor(type: string): (typeof widgets)[WidgetType] | undefined {
  return Object.hasOwn(widgets, type) ? widgets[type as WidgetType] : undefined;
}
