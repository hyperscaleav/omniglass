import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { moreWords, reportedEventsQuery, reportedLogsQuery, type ReportedOwnerArg } from "../lib/reported";
import { useRead } from "../lib/read";
import { fmtTime } from "../lib/format";
import type { TimeRange } from "../lib/time_range";
import Eyebrow from "./Eyebrow";
import { OwnerLink } from "./ReportedValues";
import { useOwnerAddress } from "../lib/owner_address";
import LoadFailed from "./LoadFailed";

// ReportedEvents (#3739) is the events and log lines a service reported on
// others, newest first, on its Timeline under the range the page holds. Each
// row names and links the component or system it landed on. It draws nothing
// when there is nothing to show (a quiet state takes no space); what the
// reader may not view is counted, never named.

type Row = { id: string; ts: string; what: "event" | "log"; text: string; owner_kind: string; owner_id: string; owner: string; owner_label?: string };

// With an owner given, it is what the service reported on that one thing, for
// the side panel: no place to name on each row.
export default function ReportedEvents(props: { component: string; range: TimeRange; owner?: ReportedOwnerArg }): JSX.Element {
  const ev = useRead(reportedEventsQuery, () => [props.component, props.range, props.owner] as const, { retry: false });
  const lg = useRead(reportedLogsQuery, () => [props.component, props.range, props.owner] as const, { retry: false });
  const rows = createMemo<Row[]>(() => {
    const e = (ev.data?.rows ?? []).map((x, i): Row => ({ id: `e${i}`, ts: x.ts, what: "event", text: x.message ? `${x.key}: ${x.message}` : x.key, owner_kind: x.owner_kind, owner_id: x.owner_id, owner: x.owner, owner_label: x.owner_label }));
    const l = (lg.data?.rows ?? []).map((x, i): Row => ({ id: `l${i}`, ts: x.ts, what: "log", text: x.message, owner_kind: x.owner_kind, owner_id: x.owner_id, owner: x.owner, owner_label: x.owner_label }));
    return [...e, ...l].sort((a, b) => (a.ts < b.ts ? 1 : a.ts > b.ts ? -1 : 0));
  });
  const addressOf = useOwnerAddress(() => rows().length > 0 && !props.owner);
  const more = () => (ev.data?.more ? (lg.data?.more ? "events and log lines" : "events") : lg.data?.more ? "log lines" : "");
  // A panel over one thing (owner given) says it itself, once for all it reads.
  const failed = () => (props.owner ? undefined : (ev.error ?? lg.error));
  const retry = () => [ev, lg].forEach((r) => r.error && r.refetch());
  return (
    <>
      <Show when={failed()}>
        <LoadFailed what="what it reported on others" error={failed()} retrying={ev.isFetching || lg.isFetching} onRetry={retry} />
      </Show>
      <Show when={rows().length > 0}>
        <section data-testid="reported-events" class="flex min-w-0 flex-col gap-1 text-sm">
          <Show when={props.owner} fallback={<Eyebrow label="Reported on others" hint="Events and log lines this component sent in about the components and systems it manages or schedules. Each one also shows on the page it landed on, managed by or scheduled by this component." />}>
            <Eyebrow label="Events and logs" />
          </Show>
          <Show when={rows().length > 0}>
            <ul class="flex flex-col divide-y divide-base-300">
              <For each={rows()}>
                {(r) => (
                  <li data-testid="reported-event-row" class="flex flex-wrap items-baseline gap-x-3 gap-y-0.5 py-1.5">
                    <span class="w-28 flex-none whitespace-nowrap text-xs text-muted">{fmtTime(r.ts)}</span>
                    <span class="w-10 flex-none text-[11px] uppercase tracking-wide text-faint">{r.what}</span>
                    <Show when={!props.owner}><OwnerLink kind={r.owner_kind} id={r.owner_id} name={r.owner} label={r.owner_label} address={addressOf(r.owner_kind, r.owner_id)} /></Show>
                    <span class="min-w-0 flex-1 break-words text-xs">{r.text}</span>
                  </li>
                )}
              </For>
            </ul>
          </Show>
          <Show when={more()}>{(what) => <p data-testid="reported-more" class="text-xs text-muted">{moreWords(what())}</p>}</Show>
        </section>
      </Show>
    </>
  );
}
