import { For, Show, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { Alarm } from "../lib/alarms";
import { withBase } from "../lib/base";
import { rootSuffix, rootWords, type AlarmRoot } from "../lib/consequence";
import { describeError, fmtTime } from "../lib/format";
import { useSeverity } from "../lib/severity";
import { durationText } from "../lib/timeline";
import AlarmActions from "./AlarmActions";
import AlarmInstance from "./AlarmInstance";
import AlarmTimeline, { createTimelineToggles } from "./AlarmTimeline";
import Button from "./Button";
import SeverityBadge from "./SeverityBadge";
import { SnoozedBadge } from "./SnoozeButton";

// BoxAlarm is one active alarm as the box reads it. A system's AlarmRow
// (lib/system_zoom) already has this shape; a component's alarm is put in it by
// componentBoxAlarm.
export type BoxAlarm = {
  id: string;
  severity: string;
  message: string;
  instance?: string;
  raisedAt: string;
  // What it is on. Its actions are written to the component, or to the system
  // where it is on a system (this one, or a child in a slot).
  component: string;
  componentId: string | null;
  systemId?: string;
  // Where its member sits in the system ("in Main display", or "not in a slot"), if it does.
  where?: string;
  // The rule that raised it, handed to Troubleshoot.
  raisedByRule?: string | null;
  acknowledged: boolean;
  acknowledgedAt?: string | null;
  acknowledgedBy?: string;
  snoozedUntil?: string | null;
  snoozedBy?: string;
  // An upstream's alarm explains this one, and which (null where the reader may
  // not open it). Nested is below that alarm in the same list.
  consequential: boolean;
  root: AlarmRoot | null;
  nested?: boolean;
};

// componentBoxAlarm is a component's own alarm as the box reads it.
export const componentBoxAlarm = (componentId: string) => (a: Alarm): BoxAlarm => ({
  id: a.id,
  severity: a.severity,
  message: a.message,
  instance: a.instance,
  raisedAt: a.raised_at,
  component: a.component,
  componentId,
  raisedByRule: a.raised_by_rule,
  acknowledged: !!a.acknowledged,
  acknowledgedAt: a.acknowledged_at,
  acknowledgedBy: a.acknowledged_by,
  snoozedUntil: a.snoozed_until,
  snoozedBy: a.snoozed_by,
  consequential: !!a.consequential,
  root: a.root_alarm ?? null,
});

// How many alarms show in full. Past this the list scrolls, at about the height
// of three: one line each where there is room, two or three where there is not.
const SHOWN_IN_FULL = 3;
const CAP = "max-h-60 overflow-y-auto @2xl:max-h-36";

const TONE: Record<string, string> = { outage: "border-error/40 bg-error/5", degraded: "border-warning/40 bg-warning/5" };

// Who has looked at an alarm, and when.
const ackWords = (a: BoxAlarm): string =>
  a.acknowledged ? `acknowledged${a.acknowledgedBy ? ` by ${a.acknowledgedBy}` : ""}${a.acknowledgedAt ? ` ${fmtTime(a.acknowledgedAt)}` : ""}` : "unacknowledged";

// AlarmsBox is the active alarms at the top of an Overview, on a system's page
// and a component's alike (#3203). It fits what it holds (ADR-3203): nothing at
// all while nothing is alarming, every alarm in full up to three, a scroll past
// that. So the sections below it move when an alarm opens or clears; that is
// accepted, because a box held open for alarms that are not there reads as a
// fault of its own.
//
// Drawing nothing means "no active alarms", so a read that has not answered, or
// failed, says so in its place: pass no alarms (undefined) until it answers, and
// its error.
export default function AlarmsBox<T extends BoxAlarm>(props: {
  alarms: T[] | undefined;
  error?: unknown;
  onRetry?: () => void;
  // The health the owner reads, which the box takes its color from: each alarm
  // wears its own severity.
  health?: string | null;
  now: number;
  // What a page adds to a row, after the message: what the alarm is on, or the
  // rule that raised it.
  about?: (alarm: () => T) => JSX.Element;
  // Opens an upstream component over the page; without it the name is a link.
  onOpenComponent?: (id: string) => void;
}): JSX.Element {
  const scale = useSeverity();
  const timelines = createTimelineToggles();
  const snoozeSurface = createUniqueId();
  const shown = () => props.alarms ?? [];
  // An open timeline lifts the cap: it is the reader's own action, and a
  // history does not read through a slot three rows high.
  const capped = () => shown().length > SHOWN_IN_FULL && !shown().some((a) => timelines.isOpen(a.id));

  // The first consequence sits right under its cause; a later one has others
  // between, so it names the cause, and the part it is
  // on: two parts' alarms can say the same.
  const causeAbove = (a: T): string => {
    const list = shown();
    const before = list[list.findIndex((x) => x.id === a.id) - 1];
    if (before && before.id === a.root?.id) return "caused by the alarm above";
    const what = a.root?.message ?? "an alarm";
    return a.root?.component ? `caused by ${what} on ${a.root.component}` : `caused by ${what}, above`;
  };

  const Upstream = (p: { id: string; name: string }) => (
    <Show when={props.onOpenComponent} fallback={<a href={withBase(`/components/${p.id}`)} class="font-data hover:underline">{p.name}</a>}>
      {(open) => <button type="button" class="cursor-pointer font-data hover:underline" onClick={() => open()(p.id)}>{p.name}</button>}
    </Show>
  );

  const row = (a: () => T) => (
    <div
      class="flex flex-col gap-1.5"
      data-testid="alarms-box-row"
      data-alarm={a().id}
      data-nested={a().nested ? "true" : undefined}
    >
      {/* The controls sit in one right-aligned group, so every row's buttons
          line up whatever its message's width. */}
      <div class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
        <SeverityBadge name={a().severity} />
        <Show when={scale().effect(a().severity) === "none"}>
          <span class="shrink-0 text-[11px] text-faint" data-testid="alarm-no-effect">does not affect health</span>
        </Show>
        {/* A real basis, so a long message wraps beside its badge in a narrow
            box instead of running into what follows. */}
        <span class="min-w-0 flex-1 basis-48 break-words @2xl:flex-initial @2xl:basis-auto" data-testid="alarm-message">{a().message}<AlarmInstance instance={a().instance} /></span>
        {props.about?.(a)}
        <span class="text-xs text-faint">{[a().where, durationText(props.now - Date.parse(a().raisedAt)), ackWords(a())].filter(Boolean).join(" · ")}</span>
        {/* Its cause is in this list, above it. Words, not an indent: the one it
            explains is often the alarm that sets the owner's health. */}
        <Show when={a().nested}>
          <span data-testid="alarm-root" class="text-xs text-base-content/80">{causeAbove(a())}</span>
        </Show>
        <Show when={a().consequential && !a().nested}>
          <span data-testid="alarm-root" class="text-xs text-base-content/80">
            <Show when={a().root} fallback="upstream outage">
              {(r) => (
                <Show when={r().component_id} fallback={<>explained by {rootWords(r(), fmtTime)}</>}>
                  <>upstream <Upstream id={r().component_id} name={r().component} />{rootSuffix(r(), fmtTime)}</>
                </Show>
              )}
            </Show>
          </span>
        </Show>
        <span data-testid="alarm-controls" class="ml-auto flex min-w-0 max-w-full items-center gap-1">
          <SnoozedBadge alarm={{ id: a().id, snoozed_until: a().snoozedUntil ?? undefined, snoozed_by: a().snoozedBy }} />
          <AlarmActions
            componentId={a().componentId ?? ""}
            systemId={a().componentId ? undefined : a().systemId}
            alarm={{ id: a().id, message: a().message, component: a().component, raised_by_rule: a().raisedByRule, raised_at: a().raisedAt, acknowledged: a().acknowledged, snoozed_until: a().snoozedUntil ?? undefined, snoozed_by: a().snoozedBy }}
            surface={snoozeSurface}
            wrap
            show={{ ack: !!(a().componentId || a().systemId), snooze: !!(a().componentId || a().systemId), troubleshoot: true, command: !!a().componentId, timeline: a().componentId ? timelines : undefined }}
          />
        </span>
      </div>
      <Show when={a().componentId && timelines.isOpen(a().id)}>
        <AlarmTimeline component={a().componentId!} alarmId={a().id} id={timelines.panelId(a().id)} label={timelines.label(a().message)} />
      </Show>
    </div>
  );

  return (
    <>
      <Show when={props.error || !props.alarms}>
        <section data-testid="alarms-box-unread" class="flex flex-col gap-1.5">
          <Show when={shown().length === 0}><h2 class="eyebrow">Alarms</h2></Show>
          <Show when={props.error} fallback={<p class="text-sm text-faint">Loading…</p>}>
            <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs">
              <span>The alarms could not be read: {describeError(props.error)}</span>
              <Show when={props.onRetry}>
                <Button size="xs" intent="quiet" onClick={() => props.onRetry!()}>Retry</Button>
              </Show>
            </div>
          </Show>
        </section>
      </Show>
      <Show when={shown().length > 0}>
        <section data-testid="alarms-box" class={`flex flex-col gap-1.5 rounded-box border p-3 ${TONE[props.health ?? ""] ?? "border-base-300"}`}>
          {/* The cut can fall between two rows, so a list that scrolls says how
              many it holds. */}
          <h2 class="eyebrow">{shown().length > SHOWN_IN_FULL ? `Alarms (${shown().length})` : "Alarms"}</h2>
          <div data-testid="alarms-box-list" class={`flex flex-col gap-1.5 ${capped() ? CAP : ""}`}>
            <For each={shown()} keyed={(a) => a.id}>{(a) => row(a)}</For>
          </div>
        </section>
      </Show>
    </>
  );
}
