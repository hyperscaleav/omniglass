import { For, Match, Show, Switch, createMemo, createSignal } from "solid-js";
import { useRead } from "../lib/read";
import { eventsQuery, type ComponentEvents } from "../lib/events";
import { logsQuery, outpostLogsQuery, type ComponentLog, type ComponentLogs, type OutpostLogs } from "../lib/logs";
import { systemEventsQuery, systemLogsQuery, type SystemEvent, type SystemLog, type SystemLogs } from "../lib/system_activity";
import { EMPTY_FILTER, fromEvent, fromLog, isFiltered, keepRows, type Occurrence, type OccurrenceFilter } from "../lib/occurrence";
import { DEFAULT_RANGE, rangePhrase, type TimeRange } from "../lib/time_range";
import Eyebrow from "./Eyebrow";
import OccurrenceFilters from "./OccurrenceFilters";
import OccurrenceRow from "./OccurrenceRow";
import LoadFailed from "./LoadFailed";

// OccurrenceList is the one list of events or log lines on the system and the
// component pages (#2437): a section head (title, count, info tip), the one
// filter bar, and a row per occurrence through OccurrenceRow. It owns its read
// and the filter, narrowed server-side, so the same list serves a component's
// events, a system's members' events, either's logs, and an outpost's self-logs
// (which take no filter). A system's list labels each row with the member that
// wrote it.
export type OccurrenceScope = { type: "component" | "system" | "outpost"; name: string };

// Each lane's own response is cached by its query, so the list shares its entries
// with every other reader of the same read; the rows are normalized from it.
type Raw = ComponentEvents | SystemEvent[] | ComponentLogs | SystemLogs | OutpostLogs;

function normalize(kind: "events" | "logs", scope: OccurrenceScope, raw: Raw | undefined): { rows: Occurrence[]; sources: string[] } {
  if (!raw) return { rows: [], sources: [] };
  if (kind === "events") {
    const events = Array.isArray(raw) ? raw : "events" in raw ? raw.events : [];
    return { rows: events.map((e, i) => fromEvent(e, i, scope.name)), sources: [] };
  }
  const r = raw as { logs?: (ComponentLog | SystemLog)[]; sources?: string[] };
  return { rows: (r.logs ?? []).map(fromLog), sources: r.sources ?? [] };
}

export default function OccurrenceList(p: {
  kind: "events" | "logs";
  scope: OccurrenceScope;
  title?: string;
  hint: string;
  // The page's one time range (#2750), the last 24 hours when absent. An
  // outpost's self-logs take none: they read the server's last 24 hours.
  range?: TimeRange;
  // How often to re-read, for a page that polls.
  refetchMs?: number;
}) {
  const range = () => p.range ?? DEFAULT_RANGE;
  const phrase = () => (p.scope.type === "outpost" ? "the last 24 hours" : rangePhrase(range()));
  const [filter, setFilter] = createSignal<OccurrenceFilter>(EMPTY_FILTER);
  const filterable = () => p.scope.type !== "outpost";
  // Each lane is its own read; only the one this list shows is on. A changed
  // filter keeps the last answer on screen until the new one lands, so the list
  // does not flash empty between them.
  const opts = { refetchInterval: p.refetchMs, keepPrevious: true };
  const on = (kind: "events" | "logs", type: OccurrenceScope["type"]) => p.kind === kind && p.scope.type === type;
  const events = useRead(
    eventsQuery,
    () => on("events", "component") && ([p.scope.name, filter().key ?? "", filter().source ?? "", filter().q ?? "", range()] as const),
    opts,
  );
  const systemEvents = useRead(
    systemEventsQuery,
    () => on("events", "system") && ([p.scope.name, filter().key ?? "", filter().source ?? "", filter().q ?? "", range()] as const),
    opts,
  );
  const logs = useRead(
    logsQuery,
    () => on("logs", "component") && ([p.scope.name, filter().severity ?? "", filter().source ?? "", filter().q ?? "", range()] as const),
    opts,
  );
  const systemLogs = useRead(
    systemLogsQuery,
    () => on("logs", "system") && ([p.scope.name, filter().severity ?? "", filter().source ?? "", filter().q ?? "", range()] as const),
    opts,
  );
  const outpostLogs = useRead(outpostLogsQuery, () => on("logs", "outpost") && ([p.scope.name] as const), opts);
  const q = () => {
    if (p.kind === "events") return p.scope.type === "system" ? systemEvents : events;
    if (p.scope.type === "outpost") return outpostLogs;
    return p.scope.type === "system" ? systemLogs : logs;
  };
  const view = createMemo<{ rows: Occurrence[]; sources: string[] }>((prev) => {
    const v = normalize(p.kind, p.scope, q().data as Raw | undefined);
    // A re-read keeps the rows it already built, so an open detail stays open (#2936).
    return { rows: keepRows(prev?.rows ?? [], v.rows), sources: v.sources };
  });
  const rows = () => view().rows;
  const noun = () => (p.kind === "events" ? "event" : "line");
  const what = () => (p.kind === "events" ? "events" : "log lines");
  return (
    <section data-testid={p.kind === "events" ? "events-tab" : "logs-tab"} class="flex min-w-0 flex-col gap-2">
      <Eyebrow
        label={p.title ?? (p.kind === "events" ? "Events" : "Logs")}
        hint={p.hint}
        right={
          <Show when={rows().length}>
            <span class="text-[11px] text-faint">{rows().length} in {phrase()}</span>
          </Show>
        }
      />
      <Show when={filterable()}>
        <OccurrenceFilters kind={p.kind} filter={filter()} sources={view().sources} onChange={setFilter} />
      </Show>
      <Show when={q().isError}>
        <LoadFailed what={what()} error={q().error} retrying={q().isFetching} onRetry={() => q().refetch()} />
      </Show>
      <Show
        when={rows().length}
        fallback={
          <Show when={!q().isError}>
          <div class="rounded-box border border-dashed border-base-300 px-3 py-4 text-center text-[12px] text-faint">
            <Switch fallback={isFiltered(filter()) ? `No ${noun()} matches the filter in ${phrase()}.` : `No ${what()} in ${phrase()}.`}>
              <Match when={q().isLoading}>Loading {what()}…</Match>
            </Switch>
          </div>
          </Show>
        }
      >
        <ul class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={rows()}>{(o) => <OccurrenceRow o={o} showSource={p.scope.type === "system"} />}</For>
        </ul>
      </Show>
    </section>
  );
}
