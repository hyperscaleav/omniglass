import { For, Show, createMemo } from "solid-js";
import AlarmInstance from "./AlarmInstance";
import { useNavigate } from "@solidjs/router";
import { useQuery } from "@tanstack/solid-query";
import HealthBadge from "./HealthBadge";
import SeverityBadge from "./SeverityBadge";
import { useSeverity } from "../lib/severity";
import { FLEET_VIEW_KEY, fleetView } from "../lib/fleet";
import { systemHealth, systemHealthKey } from "../lib/health";
import { STANDARDS_KEY, listStandards } from "../lib/standards";
import { SYSTEMS_KEY, listSystems } from "../lib/systems";
import { alarmRows, sinceOf } from "../lib/system_zoom";
import { slotStrip } from "../lib/slot_strip";
import { entityLabel } from "../lib/entities";
import { fmtTime } from "../lib/format";
import { durationText } from "../lib/timeline";

// SystemSummary (#872): one system at a location holding several, in brief. What
// it is (label, standard), whether it needs somebody (health, since-when,
// the why), its slot arithmetic only while something is missing, and how
// many components it holds. Choosing it opens the system's own view, where
// its location is the card of context.
//
// It takes the system's id, not its object, and reads the object itself: a
// fresh fleet read can hand back a new object for the same system, and a
// list iterating objects would rebuild the card (and refetch its reads) on
// every one, which is a request storm.
// `onOpen` lets a host open the system in place (a detail body pushes its
// blade on the ambient stack); without it the card goes to the system's page.
export default function SystemSummary(props: { systemId: string; onOpen?: (id: string) => void }) {
  const navigate = useNavigate();
  const now = Date.now();
  const view = useQuery(() => ({ queryKey: FLEET_VIEW_KEY, queryFn: fleetView }));
  const system = () => (view.data?.systems ?? []).find((x) => x.id === props.systemId);
  const health = useQuery(() => ({ queryKey: systemHealthKey(props.systemId), queryFn: () => systemHealth(props.systemId), staleTime: 30_000 }));
  const systems = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems }));
  const standards = useQuery(() => ({ queryKey: STANDARDS_KEY, queryFn: listStandards }));
  const standard = createMemo(() => {
    const h = (systems.data ?? []).find((s) => s.id === props.systemId)?.standard;
    const row = h ? (standards.data ?? []).find((s) => s.name === h) : undefined;
    return row ? entityLabel(row) : h ?? "";
  });
  const scale = useSeverity();
  const why = createMemo(() => (health.data ? alarmRows(health.data, scale().levels) : []));
  const strip = createMemo(() => (health.data ? slotStrip(health.data) : undefined));
  const count = () => (system()?.dots ?? []).length;
  return (
    <button
      type="button"
      data-testid={`system-summary-${props.systemId}`}
      class="card flex cursor-pointer flex-col gap-2 border border-base-300 bg-base-200 p-4 text-left text-sm hover:border-primary/50"
      onClick={() => (props.onOpen ? props.onOpen(props.systemId) : navigate(`/systems/${props.systemId}`))}
    >
      <span class="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span class="font-semibold">{system() ? entityLabel(system()!) : ""}</span>
        <HealthBadge health={system()?.health ?? undefined} size="sm" />
        <Show when={health.data && sinceOf(health.data, now)}>
          {(sc) => <span data-testid="summary-since" class="tabular-nums text-muted">since {fmtTime(sc().ts)} · {durationText(sc().ms)}</span>}
        </Show>
      </span>
      <span class="flex flex-wrap items-center gap-x-2 text-muted">
        <Show when={standard()}><span>{standard()}</span><span class="text-faint">·</span></Show>
        <span class="tabular-nums">{count()} {count() === 1 ? "component" : "components"}</span>
        <Show when={strip() && strip()!.empty > 0}>
          <span class="text-faint">·</span>
          <span class="tabular-nums text-incomplete">{strip()!.filled} of {strip()!.total} slots filled</span>
        </Show>
        <Show when={strip() && strip()!.hidden > 0}>
          <span class="text-faint">·</span>
          <span data-testid="summary-hidden-occupants" class="tabular-nums text-muted">{strip()!.hiddenNote}</span>
        </Show>
      </span>
      <For each={why()}>
        {(a) => (
          <span class="flex items-baseline gap-2 text-xs">
            <SeverityBadge name={a.severity} size="xs" />
            <span class="font-data text-base-content/80">{a.component}</span>
            <span class="min-w-0 flex-1 truncate text-muted">{a.message}<AlarmInstance instance={a.instance} /></span>
          </span>
        )}
      </For>
    </button>
  );
}
