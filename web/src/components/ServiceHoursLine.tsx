import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import CascadeSource from "./CascadeSource";
import ListProblems from "./ListProblems";
import { entityLabel } from "../lib/entities";
import { effectiveServiceHoursQuery, hoursSummary, sourceOf, type OwnerKind } from "../lib/schedule";

// useEffectiveServiceHours: the schedule that applies to a location or a
// system, read from the server (it walks the tree and knows what the caller may
// read, #4172).
export function useEffectiveServiceHours(kind: () => OwnerKind, id: () => string) {
  const read = useRead(effectiveServiceHoursQuery, () => [kind(), id()] as const);
  return { read, effective: () => read.data };
}

// ServiceHoursLine: the one read-only line saying which service hours
// applies, its hours beside it, and where it was set as the tooltip. It is
// shown on Configure only: nothing reads the hours yet, so an Overview beside
// Uptime would suggest Uptime counts them (#3331).
export default function ServiceHoursLine(props: { kind: OwnerKind; id: string }): JSX.Element {
  const { read, effective } = useEffectiveServiceHours(() => props.kind, () => props.id);
  return (
    <Show
      when={effective()}
      fallback={
        <Show when={read.error} fallback={<span class="text-sm text-faint">Reading…</span>}>
          <div data-testid="service-hours-unread"><ListProblems reads={[["service hours", read]]} /></div>
        </Show>
      }
    >
      {(e) => (
        <span class="flex flex-wrap items-baseline gap-x-3 text-sm">
          <CascadeSource source={sourceOf(e().source, props.kind, e().assigned_here)} data-testid="service-hours-name">{entityLabel(e().schedule)}</CascadeSource>
          <span data-testid="service-hours-hours" class="text-base-content/70">{hoursSummary(e().schedule.weekly)}</span>
          <span data-testid="service-hours-zone" class="text-faint">{e().schedule.time_zone}</span>
        </span>
      )}
    </Show>
  );
}
