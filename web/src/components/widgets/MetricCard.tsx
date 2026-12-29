// The metric card widget (#1831): each entity's current value and unit, in a
// card of its own, marked when past a threshold, with its history under it
// when asked.
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import { TriangleAlert } from "../icons";
import TimeseriesChart from "../TimeseriesChart";
import { thresholdFor, type MetricCardOptions } from "../../lib/widget_options";
import MetricWidget, { type WidgetProps } from "./MetricWidget";

export default function MetricCard(props: WidgetProps<MetricCardOptions>): JSX.Element {
  return (
    <MetricWidget binding={props.binding} hub={props.hub}>
      {(view, words) => (
        <ul class="grid grid-cols-[repeat(auto-fill,minmax(min(10rem,100%),1fr))] gap-2">
          <KeyedFor each={view().series} by={(s) => s.id}>
            {(s) => {
              const past = () => thresholdFor(s().last, props.options.thresholds);
              const name = () => ((props.binding.keys?.length ?? 0) > 1 ? `${s().label} · ${words.label(s().key)}` : s().label);
              const why = () => `${past()!.when === "above" ? "Above" : "Below"} ${words.value(s().key, past()!.value)}`;
              return (
                <li
                  data-testid="metric-card"
                  data-tone={past()?.tone}
                  class={["flex min-w-0 flex-col gap-1 rounded-box border bg-base-200 p-3", { "border-base-300": !past(), "border-warning/60": past()?.tone === "warning", "border-error/60": past()?.tone === "error" }]}
                >
                  <span class="text-xs text-base-content/70 [overflow-wrap:anywhere]">{name()}</span>
                  <span class={["tnum flex items-center gap-1.5 font-data text-2xl [overflow-wrap:anywhere]", { "text-warning": past()?.tone === "warning", "text-error": past()?.tone === "error" }]}>
                    {words.value(s().key, s().last)}
                    <Show when={past()}>
                      <span role="img" aria-label={why()} class="flex-none">
                        <TriangleAlert size={16} />
                      </span>
                    </Show>
                  </span>
                  <Show when={props.options.sparkline}>
                    <TimeseriesChart spark fluid samples={s().samples} buckets={s().buckets} resolutionMs={view().stepMs} now={view().now} windowMs={view().windowMs} unit={words.unit(s().key)} />
                  </Show>
                </li>
              );
            }}
          </KeyedFor>
        </ul>
      )}
    </MetricWidget>
  );
}
