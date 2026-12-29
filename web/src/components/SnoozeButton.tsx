import { mayHaveLanded } from "../api/client";
import { For, Show, createSignal } from "solid-js";
import { revalidated } from "../lib/read";
import type { JSX } from "@solidjs/web";
import Popover from "./ui/Popover";
import Button from "./Button";
import ActionFailure from "./ActionFailure";
import { Moon } from "./icons";
import { ALARM_TIMELINE_PREFIX, COMPONENT_ALARMS_PREFIX, FLEET_ALARMS_PREFIX, SNOOZE_PRESETS, SYSTEM_ALARMS_PREFIX, snoozeAlarm, snoozedUntilWords, unsnoozeAlarm, type AlarmOwner } from "../lib/alarms";
import { SYSTEM_HEALTH_PREFIX, componentHealthsQuery } from "../lib/health";
import { fleetViewQuery } from "../lib/fleet";
import { can, useMe } from "../lib/auth";
import { describeError, fmtTime } from "../lib/format";
import Tooltip from "./ui/Tooltip";

type Snoozable = { id: string; message?: string; snoozed_until?: string; snoozed_by?: string };

// A control's accessible name (#1404): its visible word, then the alarm it acts
// on, so a page of alarms offers "Snooze No route to host" and "Snooze Touch
// input lost" rather than the same plain word per row. The visible word leads,
// so the name still contains the label a sighted reader sees.
const acting = (verb: string, alarm: Snoozable) => (alarm.message ? `${verb} ${alarm.message}` : verb);

// Which control's duration menu is open, and the last error of each, held
// outside the row: an alarm list that polls hands its rows new objects, so a
// row (and any state it owned) is rebuilt every few seconds, and a menu or an
// error held in the row would vanish under the operator. The key is the
// surface (a list-owned id from createUniqueId, which outlives its rows) plus
// the alarm, since one alarm is often on screen twice at once (the blade's
// Alarms box and its alarms panel), and two menus opened together would
// dismiss each other.
const [openMenu, setOpenMenu] = createSignal<string | null>(null);
const [errors, setErrors] = createSignal<Record<string, Failure>>({});
// The write Retry replays, held beside its error and keyed the same way, so a
// row a poll rebuilds still retries what failed.
const retries = new Map<string, () => Promise<unknown>>();
type Failure = { detail: string; lost: boolean };
const setError = (key: string, failure: Failure | null) =>
  setErrors((prev) => {
    const next = { ...prev };
    if (failure) next[key] = failure;
    else delete next[key];
    return next;
  });

// What a snooze is, against the three acts it is mistaken for: the tooltip on
// the control, so the difference is taught where the choice is made.
export const SNOOZE_TIP =
  "Silence this alarm's notifications for a while: nobody is paged, mailed or told in their inbox about it raising or clearing, and what it suppresses stays on the timeline, reading snoozed. " +
  "Unlike acknowledging, it records nothing about who has seen it. Unlike opting out, it silences everyone. Unlike pausing a rule, it silences this alarm alone. " +
  "If it is still raised when the snooze ends, people are told again.";

// SnoozedBadge (#1318): the snooze on the alarm, for every reader
// (a viewer sees it and holds no control). It names who set it and the exact
// deadline in its tooltip. `short` says only "snoozed", for a one-line row.
export function SnoozedBadge(props: { alarm: Snoozable; short?: boolean; class?: string }): JSX.Element {
  return (
    <Show when={props.alarm.snoozed_until}>
      {(until) => (
        <Tooltip as="span" tabIndex={0}
          class={`badge badge-snoozed badge-xs h-auto min-h-4 shrink-0 whitespace-nowrap ${props.class ?? ""}`}
          content={`Its notifications are recorded, not sent, until ${fmtTime(until())}${props.alarm.snoozed_by ? `, snoozed by ${props.alarm.snoozed_by}` : ""}`}
        >
          {props.short ? "snoozed" : snoozedUntilWords(until())}
        </Tooltip>
      )}
    </Show>
  );
}

// SnoozeButton (#1318) sits beside AcknowledgeButton wherever an alarm offers
// acknowledgement. A snooze is stored on the alarm's component and dedup key, so
// snoozing one alarm silences every alarm raised for the same thing, the
// next re-raise included. It is gated on its own permission,
// alarm:snooze, never on the component's update (ADR-1318), and renders
// nothing for a caller who may not. Unsnoozed, it opens a menu of durations;
// snoozed, it ends the snooze early.
export default function SnoozeButton(props: { componentId: string; alarm: Snoozable; surface: string }): JSX.Element {
  const me = useMe();
  return <SnoozeControl componentId={props.componentId} alarm={props.alarm} surface={props.surface} allowed={can(me.data, "alarm", "snooze")} />;
}

// SnoozeControl is the control itself, for a surface that already knows the
// caller's permissions (the alarms panel takes them as props, as it does
// canAcknowledge). Its failure floats under the AlarmActions group, one short
// line with Retry (ActionFailure), never in the row's flow.
// A system's alarm (#3200) passes its owner: the snooze is the system's.
// `compact` draws the moon alone, amber while the alarm is snoozed.
export function SnoozeControl(props: { componentId: string; owner?: AlarmOwner; alarm: Snoozable; surface: string; allowed: boolean; compact?: boolean }): JSX.Element {
  const owner = () => props.owner ?? props.componentId;
  const [busy, setBusy] = createSignal(false);
  const key = () => `${props.surface}:${props.alarm.id}`;
  const err = () => errors()[key()] ?? null;
  const run = async (write: () => Promise<unknown>) => {
    retries.set(key(), write);
    setBusy(true);
    setError(key(), null);
    setOpenMenu(null);
    try {
      await write();
      retries.delete(key());
      await revalidated([
        COMPONENT_ALARMS_PREFIX,
        fleetViewQuery.key,
        componentHealthsQuery.key,
        FLEET_ALARMS_PREFIX,
        ALARM_TIMELINE_PREFIX,
        // A system's own alarms ride its health report (#3200).
        SYSTEM_HEALTH_PREFIX,
        SYSTEM_ALARMS_PREFIX,
      ]);
    } catch (e) {
      setError(key(), { detail: describeError(e), lost: mayHaveLanded(e) });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Show when={props.allowed}>
      <Show
        when={!props.alarm.snoozed_until}
        fallback={
          <Button size="xs" intent={props.compact ? "warn" : "quiet"} square={props.compact} icon={props.compact ? Moon : undefined} loading={busy()} label={acting("Unsnooze", props.alarm)} title={props.compact ? "Snoozed. Click to end the snooze now" : "End the snooze now. If the alarm is still raised, people are told again."} tipThrough={props.compact}
            onClick={() => void run(() => unsnoozeAlarm(owner(), props.alarm.id))}>
            Unsnooze
          </Button>
        }
      >
        <Popover changes class={["btn btn-quiet btn-xs", { "btn-square": !!props.compact, "gap-1.5": !props.compact }]}
          placement="bottom-end"
          open={openMenu() === key()}
          onOpenChange={(o) => {
            if (o) setOpenMenu(key());
            else if (openMenu() === key()) setOpenMenu(null);
          }}
          aria-label={acting("Snooze", props.alarm)}
          title={props.compact ? "Snooze: silence this alarm for a while" : SNOOZE_TIP}
          titleThrough={props.compact}
          disabled={busy()}
          contentClass="menu z-50 w-44 rounded-box border border-base-300 bg-base-100 p-1.5 shadow-2xl focus:outline-none"
          contentLabel="Snooze for"
          content={
            <>
              <p class="menu-title px-2 pb-1 text-[10.5px]">Silence this alarm for</p>
              <ul class="flex flex-col">
                <For each={SNOOZE_PRESETS}>
                  {(p) => (
                    <li>
                      <Button intent="bare" class="px-2 py-1.5 text-left text-[12px]"
                        onClick={() => void run(() => snoozeAlarm(owner(), props.alarm.id, p.duration))}>
                        {p.label}
                      </Button>
                    </li>
                  )}
                </For>
              </ul>
            </>
          }
        >
          <Moon size={14} />
          <Show when={!props.compact}>Snooze</Show>
        </Popover>
      </Show>
      <Show when={err()}>
        {(e) => <ActionFailure what={props.alarm.snoozed_until ? "end the snooze" : "snooze"} detail={e().detail} lost={e().lost} onRetry={() => { const w = retries.get(key()); if (w) void run(w); }} />}
      </Show>
    </Show>
  );
}
