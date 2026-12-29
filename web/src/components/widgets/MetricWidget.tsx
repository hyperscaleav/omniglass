// What every metric widget shares (#1831): the metric fold on the view widget
// shell, and the catalog's words for its keys.
import type { JSX } from "@solidjs/web";
import type { ViewBinding, ViewHub } from "../../lib/binding";
import { entityLabel } from "../../lib/entities";
import { foldMetricState, initMetricState, metricView, type MetricViewModel } from "../../lib/metric_series";
import { metricTypesQuery } from "../../lib/metric_types";
import { useRead } from "../../lib/read";
import { valueWords } from "../../lib/value_format";
import ViewWidget from "./ViewWidget";

export type { WidgetProps } from "./ViewWidget";

export type MetricWords = {
  // A key's catalog label, else the key.
  label: (key: string) => string;
  unit: (key: string) => string | undefined;
  // A value with its unit; "-" for none, never 0.
  value: (key: string, v: number | undefined) => string;
};

export default function MetricWidget(props: {
  binding: ViewBinding;
  hub?: ViewHub;
  stacked?: boolean;
  children: (view: () => MetricViewModel, words: MetricWords) => JSX.Element;
}): JSX.Element {
  // Without the catalog a widget still draws, with keys for labels and no units.
  const types = useRead(metricTypesQuery);
  const type = (key: string) => types.data?.find((t) => t.name === key);
  const words: MetricWords = {
    label: (key) => entityLabel({ name: key, label: type(key)?.label }),
    unit: (key) => type(key)?.unit,
    value: (key, v) => (v === undefined ? "-" : valueWords(v, type(key)?.unit)),
  };
  return (
    <ViewWidget
      primitive="metric"
      binding={props.binding}
      hub={props.hub}
      stacked={props.stacked}
      init={initMetricState}
      fold={(s, t, now) => foldMetricState(props.binding, s, t, now)}
      view={(s, now) => metricView(props.binding, s, now)}
    >
      {(view) => props.children(view, words)}
    </ViewWidget>
  );
}
