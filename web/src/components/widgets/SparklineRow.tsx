// The sparkline row widget (#1831): a row per entity (and key and instance):
// its name, its line over the window, its latest value. In a narrow box the
// line goes under the other two, so names are never cut short. The rows share
// one time axis; each line has its own value scale.
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import TimeseriesChart from "../TimeseriesChart";
import type { MetricViewModel } from "../../lib/metric_series";
import type { NoOptions } from "../../lib/widget_options";
import MetricWidget, { type MetricWords, type WidgetProps } from "./MetricWidget";

export default function SparklineRow(props: WidgetProps<NoOptions>): JSX.Element {
  return (
    <MetricWidget binding={props.binding} hub={props.hub}>
      {(view, words) => <Rows view={view()} words={words} keyed={(props.binding.keys?.length ?? 0) > 1} />}
    </MetricWidget>
  );
}

function Rows(props: { view: MetricViewModel; words: MetricWords; keyed: boolean }): JSX.Element {
  return (
    <ul class="@container flex min-w-0 flex-col divide-y divide-base-content/10">
      <KeyedFor each={props.view.series} by={(s) => s.id}>
        {(row) => (
          <li data-testid="sparkline-entry" class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 py-1 text-sm @md:grid-cols-[minmax(0,2fr)_minmax(0,3fr)_minmax(4rem,auto)]">
            <span class="min-w-0 [overflow-wrap:anywhere]">{props.keyed ? `${row().label} · ${props.words.label(row().key)}` : row().label}</span>
            <div class="order-last col-span-2 min-w-0 @md:order-none @md:col-span-1">
              <TimeseriesChart spark fluid samples={row().samples} buckets={row().buckets} resolutionMs={props.view.stepMs} now={props.view.now} windowMs={props.view.windowMs} unit={props.words.unit(row().key)} />
            </div>
            <span class="tnum whitespace-nowrap text-right font-data">{props.words.value(row().key, row().last)}</span>
          </li>
        )}
      </KeyedFor>
    </ul>
  );
}
