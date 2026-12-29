// What the event and log list widgets share (#1832): the feed fold on the view
// widget shell, the console's one filter bar, and its one occurrence row. A
// filter is added to the binding, so the server narrows the read, and it only
// ever narrows what the binding already asks for.
import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import OccurrenceFilters from "../OccurrenceFilters";
import OccurrenceRow from "../OccurrenceRow";
import type { ViewBinding, ViewHub } from "../../lib/binding";
import { LOG_SEVERITIES } from "../../lib/logs";
import { keepRows, type Occurrence, type OccurrenceFilter } from "../../lib/occurrence";
import { feedView, foldFeed, initFeed, type FeedState, type FeedViewModel } from "../../lib/occurrence_feed";
import ViewWidget from "./ViewWidget";

export default function OccurrenceWidget(props: { primitive: "event" | "log"; binding: ViewBinding; hub?: ViewHub }): JSX.Element {
  const [filter, setFilter] = createSignal<OccurrenceFilter>({});
  const binding = createMemo<ViewBinding>(() => {
    const b = props.binding;
    const f = filter();
    if (props.primitive === "event") return f.key ? { ...b, keys: [f.key] } : b;
    return { ...b, ...(f.severity ? { severity: f.severity } : {}), ...(f.source ? { source: f.source } : {}) };
  });
  // Only the levels at or above the binding's own.
  const levels = () => {
    const floor = props.binding.severity;
    return floor ? LOG_SEVERITIES.slice(0, LOG_SEVERITIES.indexOf(floor) + 1) : LOG_SEVERITIES;
  };
  const fields = () => (props.primitive === "event" ? (["key"] as const) : props.binding.source ? (["severity"] as const) : (["severity", "source"] as const));
  return (
    <ViewWidget<FeedState, FeedViewModel>
      primitive={props.primitive}
      binding={binding()}
      hub={props.hub}
      init={(r, at) => initFeed(binding(), r, at)}
      fold={(s, t, now) => foldFeed(binding(), s, t, now)}
      view={(s, now) => feedView(binding(), s, now)}
      head={(state) => (
        <OccurrenceFilters
          kind={props.primitive === "event" ? "events" : "logs"}
          filter={filter()}
          sources={state() ? feedView(binding(), state()!, state()!.receivedAt).sources : []}
          only={fields()}
          levels={levels()}
          keys={props.binding.keys ?? undefined}
          onChange={setFilter}
        />
      )}
    >
      {(view) => <Rows view={view()} empty={props.primitive === "event" ? "No events." : "No log lines."} />}
    </ViewWidget>
  );
}

function Rows(props: { view: FeedViewModel; empty: string }): JSX.Element {
  // A history read again keeps the rows it already drew, so an open one stays.
  const rows = createMemo<Occurrence[]>((prev) => keepRows(prev ?? [], props.view.rows));
  return (
    <Show when={rows().length} fallback={<p class="text-sm text-faint">{props.empty}</p>}>
      <ul class="min-w-0 flex-none divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
        <For each={rows()}>{(o) => <OccurrenceRow o={o} showSource={o.owner !== undefined} wraps />}</For>
      </ul>
      <Show when={props.view.more}>
        <p class="text-[11px] text-faint">Newest {rows().length}</p>
      </Show>
    </Show>
  );
}
