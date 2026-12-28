import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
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
// applies, its hours beside it, and where it was assigned as the tooltip. It is
// shown on Configure only: nothing reads the hours yet, so an Overview beside
// Uptime would suggest Uptime counts them (#3331).
export default function ServiceScheduleLine(props: { kind: OwnerKind; id: string }): JSX.Element {
  const { read, effective } = useEffectiveServiceSchedule(() => props.kind, () => props.id);
  return (
    <Show
      when={effective()}
      fallback={
        <Show when={read.error} fallback={<span class="text-sm text-faint">Reading…</span>}>
          <span data-testid="service-schedule-unread" class="text-sm text-faint">Could not be read</span>
        </Show>
      }
    >
      {(e) => (
        <span class="flex flex-wrap items-baseline gap-x-3 text-sm">
          <CascadeSource source={sourceOf(e().source, props.kind, e().assigned_here)} data-testid="service-schedule-name">{entityLabel(e().service_schedule)}</CascadeSource>
          <span data-testid="service-schedule-hours" class="text-base-content/70">{hoursSummary(e().service_schedule.weekly)}</span>
          <span data-testid="service-schedule-zone" class="text-faint">{e().service_schedule.time_zone}</span>
        </span>
      )}
    </Show>
  );
}
