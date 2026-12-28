import { For, Show, createMemo } from "solid-js";
import AlarmInstance from "./AlarmInstance";
import { useNavigate } from "../lib/base";
import { useRead } from "../lib/read";
import HealthBadge from "./HealthBadge";
import SeverityBadge from "./SeverityBadge";
import { useSeverity } from "../lib/severity";
import { fleetViewQuery } from "../lib/fleet";
import { hiddenCount, hiddenNote, systemHealthQuery } from "../lib/health";
import { standardsQuery } from "../lib/standards";
import { systemsQuery } from "../lib/systems";
import { alarmRows, sinceOf } from "../lib/system_zoom";
import { canFleet, useMe } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { fmtTime } from "../lib/format";
import { durationText } from "../lib/timeline";

// SystemSummary (#872): one system at a location holding several, in brief. What
// it is (label, standard), whether it needs somebody (health, since-when,
// its alarms), and how many components and
// child systems it holds. Choosing it opens the system's own view, where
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
  const me = useMe();
  const view = useRead(fleetViewQuery);
  const system = () => (view.data?.systems ?? []).find((x) => x.id === props.systemId);
  const health = useRead(systemHealthQuery, () => [props.systemId] as const, { staleTime: 30_000 });
  const systems = useRead(systemsQuery);
  const standards = useRead(standardsQuery);
  const standard = createMemo(() => {
    const h = (systems.data ?? []).find((s) => s.id === props.systemId)?.standard;
    const row = h ? (standards.data ?? []).find((s) => s.name === h) : undefined;
    return row ? entityLabel(row) : h ?? "";
  });
  const scale = useSeverity();
  const alarms = createMemo(() => (health.data ? alarmRows(health.data, scale().levels) : []));
  // Counted as the system's own page counts them.
  const components = () => (system()?.dots ?? []).length;
  const allVisible = () => !!health.data && hiddenCount(health.data) === 0;
  const children = () => (health.data?.members ?? []).filter((m) => m.kind === "system").length;
  // A count is given only to one who may see all it counts (#4100).
  const showsComponents = () => allVisible() && canFleet(me.data, "component", "read") && (components() > 0 || children() === 0);
  const showsSystems = () => allVisible() && canFleet(me.data, "system", "read") && children() > 0;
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
        <Show when={standard()}>
          <span>{standard()}</span>
          <Show when={showsComponents() || showsSystems() || hiddenNote(health.data)}><span class="text-faint">·</span></Show>
        </Show>
        {/* A count the reader may only see part of would be wrong, so it is left out. */}
        <Show when={showsComponents()}>
          <span class="tabular-nums">{components()} {components() === 1 ? "component" : "components"}</span>
        </Show>
        <Show when={showsComponents() && showsSystems()}><span class="text-faint">·</span></Show>
        <Show when={showsSystems()}>
          <span class="tabular-nums">{children()} {children() === 1 ? "system" : "systems"}</span>
        </Show>
        <Show when={hiddenNote(health.data)}>
          {(note) => <><Show when={showsComponents() || showsSystems()}><span class="text-faint">·</span></Show><span data-testid="summary-hidden-occupants" class="tabular-nums text-muted">{note()}</span></>}
        </Show>
      </span>
      <For each={alarms()} keyed={(a) => a.id}>
        {(a) => (
          <span class="flex items-baseline gap-2 text-xs">
            <SeverityBadge name={a().severity} size="xs" />
            <span class="font-data text-base-content/80">{a().component || a().slotNames}</span>
            <span class="min-w-0 flex-1 truncate text-muted">{a().message}<AlarmInstance instance={a().instance} /></span>
          </span>
        )}
      </For>
    </button>
  );
}
