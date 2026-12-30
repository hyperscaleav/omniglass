// What the event and log list widgets share (#1832): the feed fold on the view
// widget shell, the console's one filter bar, and its one occurrence row. A
// filter is added to the binding, so the server narrows the read, and it only
// ever narrows what the binding already asks for.
import { Show, createMemo, createSignal, onCleanup } from "solid-js";
import { revalidate } from "@solidjs/router";
import type { JSX } from "@solidjs/web";
import KeyedFor from "../KeyedFor";
import OccurrenceFilters from "../OccurrenceFilters";
import OccurrenceRow from "../OccurrenceRow";
import { viewRunQuery, type ViewBinding, type ViewHub, type ViewTail } from "../../lib/binding";
import { LOG_SEVERITIES } from "../../lib/logs";
import type { OccurrenceFilter } from "../../lib/occurrence";
import { feedView, foldFeed, initFeed, type FeedState, type FeedViewModel } from "../../lib/occurrence_feed";
import ViewWidget from "./ViewWidget";

const REREAD_MS = 1500;

export default function OccurrenceWidget(props: { primitive: "event" | "log"; binding: ViewBinding; hub?: ViewHub }): JSX.Element {
  const [filter, setFilter] = createSignal<OccurrenceFilter>({});
  const binding = createMemo<ViewBinding>(() => {
    const b = props.binding;
    const f = filter();
    if (props.primitive === "event") return f.key ? { ...b, keys: [f.key] } : b;
    return { ...b, ...(f.severity ? { severity: f.severity } : {}), ...(f.source ? { source: f.source } : {}) };
  });
  // The stream carries no source, rule or alarm for an event, so the list
  // reads again soon after one lands: once for however many land meanwhile.
  let reread: { of: ViewBinding; timer: ReturnType<typeof setTimeout> } | undefined;
  onCleanup(() => clearTimeout(reread?.timer));
  const landed = (t: ViewTail) => {
    const read = binding();
    // One waiting for another filter's read does not stand in for this one's.
    if (props.primitive !== "event" || !t.events?.length || reread?.of === read) return;
    clearTimeout(reread?.timer);
    reread = {
      of: read,
      timer: setTimeout(() => {
        reread = undefined;
        void revalidate(viewRunQuery.keyFor(read));
      }, REREAD_MS),
    };
  };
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
      fold={(s, t, now) => {
        landed(t);
        return foldFeed(binding(), s, t, now);
      }}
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
  const rows = () => props.view.rows;
  return (
    <Show when={rows().length} fallback={<p class="text-sm text-faint">{props.empty}</p>}>
      <ul class="min-w-0 flex-none divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
        {/* By id: a re-read hands back a filled-in row, and an open one stays open. */}
        <KeyedFor each={rows()} by={(o) => o.id}>
          {(o) => <OccurrenceRow o={o()} showSource={o().owner !== undefined} wraps />}
        </KeyedFor>
      </ul>
      <Show when={props.view.more}>
        <p class="text-[11px] text-faint">Newest {rows().length}</p>
      </Show>
    </Show>
  );
}
