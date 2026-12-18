import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { hiddenWords, moreWords, reportedEventsQuery, reportedLogsQuery, type ReportedOwnerArg } from "../lib/reported";
import { useRead } from "../lib/read";
import { fmtTime } from "../lib/format";
import type { TimeRange } from "../lib/time_range";
import Eyebrow from "./Eyebrow";
import { OwnerLink } from "./ReportedValues";
import { useOwnerAddress } from "../lib/owner_address";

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
  const hidden = () => (ev.data?.hidden ?? 0) + (lg.data?.hidden ?? 0);
  const capped = () => !!ev.data?.hiddenCapped || !!lg.data?.hiddenCapped;
  const more = () => (ev.data?.more ? (lg.data?.more ? "events and log lines" : "events") : lg.data?.more ? "log lines" : "");
  return (
    <Show when={rows().length > 0 || hidden() > 0}>
      <section data-testid="reported-events" class="flex min-w-0 flex-col gap-1 text-sm">
        <Show when={props.owner} fallback={<Eyebrow label="Reported on others" hint="Events and log lines this service sent in about other components and systems. Each one also shows on the page it landed on, observed by this service." />}>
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
        <Show when={hidden() > 0}><p data-testid="reported-hidden" class="text-xs text-muted">{hiddenWords(hidden(), rows().length, capped())}</p></Show>
      </section>
    </Show>
  );
}
