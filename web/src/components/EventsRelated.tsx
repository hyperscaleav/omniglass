import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import RelatedList from "./RelatedList";
import LoadFailed from "./LoadFailed";
import { useRead } from "../lib/read";
import { eventsQuery } from "../lib/events";
import { systemEventsQuery } from "../lib/system_activity";
import type { TimeRange } from "../lib/time_range";

// The events picked on a timeline, each with what a Related to rule linked it to
// (#4198). The timeline's rows carry no links, so they are read from the owner's
// events, over the picked times alone. Only what the reader may open is in the
// answer.
export default function EventsRelated<T extends { id: number; ts: string }>(p: { kind: "components" | "systems"; id: string; rows: T[]; children: (row: T) => JSX.Element }): JSX.Element {
  const range = createMemo((): TimeRange => {
    const at = p.rows.map((r) => Date.parse(r.ts));
    // A second out on each side: the end is exclusive.
    return { kind: "absolute", from: Math.min(...at) - 1000, to: Math.max(...at) + 1000 };
  });
  const own = useRead(eventsQuery, () => p.kind === "components" && ([p.id, "", "", "", range()] as const), { retry: false });
  const sys = useRead(systemEventsQuery, () => p.kind === "systems" && ([p.id, "", "", "", range()] as const), { retry: false });
  const read = () => (p.kind === "components" ? own : sys);
  const related = createMemo(() => {
    const data = read().data;
    const events = Array.isArray(data) ? data : (data?.events ?? []);
    return new Map(events.map((e) => [e.id ?? "", e.related ?? []]));
  });
  return (
    <>
      <Show when={read().isError}>
        <LoadFailed what="related events" error={read().error} retrying={read().isFetching} onRetry={() => read().refetch()} />
      </Show>
      <ul class="flex max-h-64 flex-col gap-0.5 overflow-auto text-[11.5px]">
        <For each={p.rows} keyed={(r) => r.id}>
          {(row) => (
            <li class="flex flex-col gap-1">
              {p.children(row())}
              <RelatedList related={related().get(String(row().id))} />
            </li>
          )}
        </For>
      </ul>
    </>
  );
}
