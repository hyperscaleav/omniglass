import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { RowAlarm } from "../lib/alarm_row";
import type { CauseGroup } from "../lib/caused";
import { useSeverity } from "../lib/severity";
import { createToggles } from "../lib/toggles";
import { AlarmQuickActions } from "./AlarmActions";
import AcknowledgedMark from "./AcknowledgedMark";
import AlarmDuration from "./AlarmDuration";
import AlarmInstance from "./AlarmInstance";
import SeverityBadge from "./SeverityBadge";
import { SnoozedBadge } from "./SnoozeButton";
import Time from "./Time";
import Tooltip from "./ui/Tooltip";
import { ChevronDown, ChevronRight, Moon } from "./icons";

export type { RowAlarm };

// AlarmRows (#3671) is how the console lists alarms: the Alarms box on a
// system's and a component's page, and the Alarms page. One line each, the same
// thing in the same place on every line, and a click opens the alarm in the side
// panel, which holds everything a line has no room for.
//
// What an alarm caused is folded under it. The cause says how many, and shows
// the worst severity in there when it is worse than its own. Opened, the group is
// a card on a darker ground, with a line from the cause down to each alarm it
// caused.
//
// In a narrow list a row is two lines: the severity alone on the left, what is
// wrong beside it, and what it is on below that. A phone has no room for the
// buttons, so they are in the panel; a blade keeps them. The list decides by its
// own width, not the window's.

// Which times a row says: how long ago it was raised, or for a cleared one how
// long ago that was and how long it lasted.
export type AlarmTimes = "raised" | "cleared" | "all";

// createFolds is which causes are open, held by the list's owner so a poll's new
// rows do not close one.
export const createFolds = () => createToggles("alarm-caused");
type Folds = ReturnType<typeof createFolds>;

type Show3 = { on: boolean; place: boolean; times: AlarmTimes };
// The columns a wide list lays out. Place (where the thing is) joins once the
// list is wide enough for it.
export function alarmColumns(has: Show3, place: boolean): string {
  return [
    "minmax(0,1fr)",
    // With all three times on the row, the names give way to what is wrong.
    has.on && (has.times === "all" ? "clamp(9rem,20cqw,17rem)" : "clamp(9rem,26cqw,17rem)"),
    has.place && place && (has.times === "all" ? "clamp(7rem,13cqw,11rem)" : "clamp(8rem,17cqw,11rem)"),
    has.times !== "cleared" && "2.75rem",
    has.times !== "raised" && "3.25rem",
    has.times !== "raised" && "3.75rem",
    has.times === "cleared" ? "1.5rem" : "3.375rem",
  ]
    .filter(Boolean)
    .join(" ");
}
export const alarmGrid = (has: Show3) => ({ "--alarm-cols": alarmColumns(has, false), "--alarm-cols-wide": alarmColumns(has, true) });
export const ALARM_GRID = "@2xl:grid @2xl:gap-x-3 @2xl:px-3 @2xl:[grid-template-columns:var(--alarm-cols)] @4xl:[grid-template-columns:var(--alarm-cols-wide)]";

const LINE = "pointer-events-none absolute border-base-content/45";

export default function AlarmRows<T extends RowAlarm>(props: {
  groups: CauseGroup<T>[];
  folds: Folds;
  now: number;
  // What the alarm is on, and where that is; a list that is all about one thing
  // leaves them out.
  on?: (alarm: T) => JSX.Element;
  place?: (alarm: T) => JSX.Element;
  times?: AlarmTimes;
  // Taller rows with a hairline between, for a page that is all alarms.
  roomy?: boolean;
  onOpen: (alarm: T) => void;
  // Name the cause on a row whose cause is not listed with it (#4050), as plain
  // text: the cause's component, its label where it has one. A page whose
  // header used to say "caused by" says it here.
  causeName?: boolean;
  // The snooze menu's surface key (a createUniqueId the list owns).
  surface: string;
}): JSX.Element {
  const scale = useSeverity();
  const times = () => props.times ?? "raised";
  const has = (): Show3 => ({ on: !!props.on, place: !!props.place, times: times() });
  // What has cleared says nothing about how bad an open cause is now.
  const worse = (g: CauseGroup<T>): string | undefined =>
    g.caused.filter((c) => g.alarm.clearedAt || !c.clearedAt).map((c) => c.severity).reduce<string | undefined>((w, s) => (scale().rank(s) > scale().rank(w ?? g.alarm.severity) ? s : w), undefined);

  const causeOf = (a: T): string => (props.causeName && a.caused ? (a.root ? a.root.component_label || a.root.component || "another alarm" : "an upstream outage") : "");

  const Row = (p: { a: T; group?: CauseGroup<T>; under?: boolean; last?: boolean }) => {
    const open = () => !!p.group && props.folds.isOpen(p.a.id);
    const cleared = () => !!p.a.clearedAt;
    // A system's alarm names its members, except under its cause, the row above.
    // The name stays whole while the message beside it is cut. On a narrow row it
    // has the last line to itself. "caused by" says the same name better, where the
    // row has it.
    const members = () => (p.under || p.a.instance || p.a.members === causeOf(p.a) ? undefined : p.a.members || undefined);
    const wire = () => ({ id: p.a.id, message: p.a.message, acknowledged: p.a.acknowledged, acknowledged_by: p.a.acknowledgedBy, acknowledged_at: p.a.acknowledgedAt ?? undefined, snoozed_until: p.a.snoozedUntil ?? undefined, snoozed_by: p.a.snoozedBy });
    return (
      <div
        data-testid="alarm-row"
        data-alarm={p.a.id}
        data-caused={p.under ? "true" : undefined}
        class={[
          "relative grid cursor-pointer grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-2.5 py-2 pr-3 text-sm hover:bg-base-content/5 @lg:grid-cols-[auto_minmax(0,1fr)_auto_auto] @2xl:py-0",
          ALARM_GRID,
          p.under ? "pl-10" : "pl-3",
          props.roomy ? "@2xl:h-10" : "@2xl:h-8",
        ]}
        onClick={() => props.onOpen(p.a)}
      >
        {/* The line from the cause down to this alarm, and on past it to the next. */}
        <Show when={p.under}>
          <span class={`${LINE} left-6 top-0 h-[1.125rem] w-3 rounded-bl-md border-b border-l @2xl:left-[42px] @2xl:h-1/2 @2xl:w-[18px]`} />
          <Show when={!p.last}><span class={`${LINE} inset-y-0 left-6 border-l @2xl:left-[42px]`} /></Show>
        </Show>
        <Show when={open()}><span class={`${LINE} bottom-0 left-6 top-8 border-l @2xl:hidden`} /></Show>

        <div class={["contents @2xl:flex @2xl:min-w-0 @2xl:items-center @2xl:gap-3", { "@2xl:pl-[52px]": !!p.under }]}>
          <SeverityBadge name={p.a.severity} size="xs" even class="@2xl:badge-sm" />
          {/* The row's keyboard stop: Enter clicks it, and the click reaches the row. */}
          <Tooltip type="button" data-testid="alarm-message" class={`min-w-0 cursor-pointer text-left ${members() ? "flex" : "truncate"}`} content={<>{p.a.message}<AlarmInstance instance={p.a.instance || members()} /></>}>
            <Show when={members()} fallback={<>{p.a.message}<AlarmInstance instance={p.a.instance} /></>}>
              {(m) => <><span class="min-w-0 truncate">{p.a.message}</span><span data-testid="alarm-members" class="hidden max-w-48 shrink-0 truncate font-data text-muted @2xl:inline">&nbsp;on {m()}</span></>}
            </Show>
          </Tooltip>
          <Show when={members()}>
            {(m) => (
              <span data-testid="alarm-members-below" class="col-span-2 col-start-2 min-w-0 truncate pt-1 text-xs text-muted @2xl:hidden" style={{ "grid-row-start": 3 + (p.group && p.group.caused.length > 0 ? 1 : 0) + (causeOf(p.a) ? 1 : 0) }}>
                on {m()}
              </span>
            )}
          </Show>
          <SnoozedBadge short class="hidden @2xl:inline-flex" alarm={wire()} />
          <Show when={!p.under && causeOf(p.a)}>
            {(name) => (
              <span data-testid="alarm-cause" class={`col-span-2 col-start-2 ${p.group && p.group.caused.length > 0 ? "row-start-4" : "row-start-3"} min-w-0 truncate pt-1 text-xs text-muted @2xl:col-auto @2xl:row-auto @2xl:shrink-0 @2xl:pt-0`}>
                caused by {name()}
              </span>
            )}
          </Show>
          <Show when={p.group && p.group.caused.length > 0 && p.group}>
            {(g) => (
              <span class="col-span-2 col-start-2 row-start-3 inline-flex items-center gap-1.5 justify-self-start pt-1 @2xl:col-auto @2xl:row-auto @2xl:shrink-0 @2xl:pt-0" onClick={(e) => e.stopPropagation()}>
                <button
                  type="button"
                  class="inline-flex cursor-pointer items-center gap-0.5 whitespace-nowrap rounded text-xs text-base-content/80 hover:underline"
                  aria-expanded={open() ? "true" : "false"}
                  aria-controls={props.folds.panelId(p.a.id)}
                  onClick={() => props.folds.toggle(p.a.id)}
                >
                  <Show when={open()} fallback={<ChevronRight size={13} />}><ChevronDown size={13} /></Show>
                  caused {g().caused.length} {g().caused.length === 1 ? "alarm" : "alarms"}
                </button>
                <Show when={!open() && worse(g())}>{(w) => <span data-testid="alarm-worse" class="inline-flex"><SeverityBadge name={w()} size="xs" /></span>}</Show>
              </span>
            )}
          </Show>
        </div>

        <Show when={props.on}>
          {(on) => <span data-testid="alarm-on" class="col-span-2 col-start-2 row-start-2 min-w-0 truncate font-data text-[11px] text-faint @2xl:col-auto @2xl:row-auto @2xl:text-xs @2xl:text-base-content/80">{on()(p.a)}</span>}
        </Show>
        <Show when={props.place}>
          {(place) => <span data-testid="alarm-place" class="hidden min-w-0 truncate font-data text-xs text-muted @4xl:block">{place()(p.a)}</span>}
        </Show>

        {/* One time on a narrow row, with the marks its buttons would show. */}
        <span class="col-start-3 row-start-1 flex items-center justify-end gap-1.5 text-xs text-muted @2xl:hidden">
          <Show when={p.a.acknowledged}><span class="inline-flex @lg:hidden"><AcknowledgedMark by={p.a.acknowledgedBy} at={p.a.acknowledgedAt} /></span></Show>
          <Show when={p.a.snoozedUntil}><span role="img" aria-label="Snoozed" class="inline-flex @lg:hidden" style={{ color: "var(--og-snoozed)" }}><Moon size={13} /></span></Show>
          <Time short iso={p.a.clearedAt ?? p.a.raisedAt} now={props.now} />
        </span>
        <Show when={times() !== "cleared"}>
          <span data-testid="alarm-raised" class="hidden text-right text-xs text-muted @2xl:block"><Time short iso={p.a.raisedAt} now={props.now} /></span>
        </Show>
        <Show when={times() !== "raised"}>
          <span data-testid="alarm-cleared" class="hidden text-right text-xs text-muted @2xl:block"><Show when={p.a.clearedAt} fallback={<span class="text-faint">open</span>}>{(at) => <Time short iso={at()} now={props.now} />}</Show></span>
          <span class="hidden text-right text-xs text-muted @2xl:block"><Show when={cleared()}><AlarmDuration alarm={{ raised_at: p.a.raisedAt, cleared_at: p.a.clearedAt }} /></Show></span>
        </Show>
        {/* The buttons are their own targets. */}
        <span class="col-start-4 row-span-2 row-start-1 hidden justify-end @lg:flex @2xl:col-auto @2xl:row-auto" onClick={(e) => e.stopPropagation()}>
          <Show when={times() !== "cleared"} fallback={<Show when={p.a.acknowledged}><AcknowledgedMark by={p.a.acknowledgedBy} at={p.a.acknowledgedAt} /></Show>}>
            <AlarmQuickActions componentId={p.a.componentId ?? ""} systemId={p.a.componentId ? undefined : p.a.systemId} alarm={wire()} surface={props.surface} cleared={cleared()} />
          </Show>
        </span>
      </div>
    );
  };

  return (
    <ul class="flex flex-col" style={alarmGrid(has())}>
      <For each={props.groups} keyed={(g) => g.alarm.id}>
        {(g) => {
          const open = () => g().caused.length > 0 && props.folds.isOpen(g().alarm.id);
          return (
            // The card's border and margin are taken back from its rows, so
            // opening a group moves nothing in them sideways. What that puts past
            // the card's edge is clipped.
            <li class={open() ? "mx-1 my-1 overflow-clip rounded-lg border border-base-content/20 bg-base-100/70 [&_[data-alarm]]:-mx-[5px]" : props.roomy ? "border-b border-base-content/5 last:border-b-0" : ""}>
              <Row a={g().alarm} group={g()} />
              <Show when={open()}>
                <ul id={props.folds.panelId(g().alarm.id)}>
                  <For each={g().caused} keyed={(a) => a.id}>{(a, i) => <li><Row a={a()} under last={i() === g().caused.length - 1} /></li>}</For>
                </ul>
              </Show>
            </li>
          );
        }}
      </For>
    </ul>
  );
}
