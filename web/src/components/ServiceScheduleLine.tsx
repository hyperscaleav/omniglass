import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import CascadeSource from "./CascadeSource";
import { entityLabel } from "../lib/entities";
import { effectiveServiceScheduleQuery, hoursSummary, sourceOf, type OwnerKind } from "../lib/service_schedule";

// useEffectiveServiceSchedule: the schedule that applies to a location or a
// system, read from the server (it walks the tree and knows what the caller may
// read, #4172).
export function useEffectiveServiceSchedule(kind: () => OwnerKind, id: () => string) {
  const read = useRead(effectiveServiceScheduleQuery, () => [kind(), id()] as const);
  return { read, effective: () => read.data };
}

// ServiceScheduleLine: the one read-only line saying which service schedule
// applies, its hours beside it, and where it was assigned as the tooltip.
export default function ServiceScheduleLine(props: { kind: OwnerKind; id: string; heading?: boolean }): JSX.Element {
  const { effective } = useEffectiveServiceSchedule(() => props.kind, () => props.id);
  const body = (
    <Show when={effective()} fallback={<span class="text-sm text-faint">Reading…</span>}>
      {(e) => (
        <span class="flex flex-wrap items-baseline gap-x-3 text-sm">
          <CascadeSource source={sourceOf(e().source, props.kind, e().assigned_here)} data-testid="service-schedule-name">{entityLabel(e().service_schedule)}</CascadeSource>
          <span data-testid="service-schedule-hours" class="text-base-content/70">{hoursSummary(e().service_schedule.weekly)}</span>
          <span data-testid="service-schedule-zone" class="text-faint">{e().service_schedule.time_zone}</span>
        </span>
      )}
    </Show>
  );
  return (
    <Show when={props.heading} fallback={body}>
      <section data-testid="service-schedule-line" class="flex flex-col gap-1">
        <Eyebrow label="Service schedule" hint="The hours this is in service. Hover the name to see where it was assigned. A schedule on a system beats one on its location, and a nearer location beats a farther one. Nothing assigned means Always. It is changed on the Configure tab." />
        {body}
      </section>
    </Show>
  );
}
