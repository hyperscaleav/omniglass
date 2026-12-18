import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import AcknowledgeButton from "./AcknowledgeButton";
import { SnoozeControl } from "./SnoozeButton";
import TroubleshootButton from "./TroubleshootButton";
import Button from "./Button";
import { Check } from "./icons";
import AcknowledgedMark from "./AcknowledgedMark";
import SendCommandButton, { useSendCommand } from "./SendCommandButton";
import type { createTimelineToggles } from "./AlarmTimeline";
import { can, useMe } from "../lib/auth";
import type { AlarmOwner } from "../lib/alarms";

// AlarmActions (#2115): the one group of controls an alarm offers wherever it
// is read, so Acknowledge, Snooze, Troubleshoot, Clear and the timeline toggle
// can never sit at different heights or split across lines again.
//
// One group: `inline-flex flex-nowrap items-center`, every member the same `xs`
// height on one center line. The group wraps as a unit under its alarm's message
// on a narrow container (`shrink-0` on the group, so its parent's flex-wrap
// moves it whole), never member by member. It centers itself (`self-center`)
// against a message row that aligns text on its baseline, because an icon-only
// square has no baseline and would otherwise fall to its bottom edge.
//
// Each member is gated on its own permission (a control the caller may not use
// is not drawn, and the group is not drawn when none is). Callers that already
// know the permissions (the alarms panel) pass `allow`. Only this file imports
// AcknowledgeButton and SnoozeControl (alarm-actions-guard.test.ts).
//
// AlarmQuickActions (#3671) is the group on a one-line alarm row: Acknowledge
// and Snooze as icons, each in a place of its own, so a row without one of them
// still lines up with the rest. Everything else is in the side panel.
export type AlarmActionsAlarm = {
  id: string;
  message?: string;
  acknowledged?: boolean;
  snoozed_until?: string;
  snoozed_by?: string;
  // Troubleshoot hands omnibot the alarm by its component's name and rule.
  component?: string;
  raised_by_rule?: string | null;
  raised_at?: string;
};

export type AlarmActionsShow = {
  ack?: boolean;
  snooze?: boolean;
  troubleshoot?: boolean;
  // Send command (#2466): the command form with this component filled in, drawn
  // for a caller who may issue and only where a driver binds a command.
  command?: boolean;
  // The open state of the caller's timelines, from createTimelineToggles.
  timeline?: ReturnType<typeof createTimelineToggles>;
  // Clear, for a surface that offers it: the caller owns the write.
  clear?: { allowed: boolean; busy?: boolean; onClear: () => void };
};

export default function AlarmActions(props: {
  // The component's uuid, never its name: a name repeats across the fleet and
  // addresses nothing where it does (ADR-0062, #2441).
  componentId: string;
  // A system's alarm (#3200): its system's uuid. Acknowledge and Snooze then
  // write to the system's routes, and the component-only members (Send
  // command, Troubleshoot) are not drawn: the alarm has no component.
  systemId?: string;
  alarm: AlarmActionsAlarm;
  // The snooze menu's surface key (a createUniqueId the list owns).
  surface?: string;
  // A surface with a narrow slot lets the buttons wrap (and end-align) instead of
  // overflowing it; "start" lines them up on the left (the side panel).
  wrap?: boolean | "start";
  // Every button says its name, where there is room for it (the side panel).
  words?: boolean;
  show: AlarmActionsShow;
  allow?: { ack?: boolean; snooze?: boolean };
}): JSX.Element {
  const me = useMe();
  const snoozeAllowed = () => props.allow?.snooze ?? can(me.data, "alarm", "snooze");
  const owner = (): AlarmOwner | undefined => (props.systemId ? { kind: "system", id: props.systemId } : undefined);
  const sendCommand = useSendCommand(() => props.componentId);
  const commandable = () => !props.systemId && !!props.show.command && sendCommand.available();
  const troubleshootable = () =>
    !props.systemId && props.show.troubleshoot && props.alarm.component && props.alarm.raised_at
      ? { component: props.alarm.component, raised_by_rule: props.alarm.raised_by_rule, raised_at: props.alarm.raised_at, message: props.alarm.message }
      : undefined;
  // Members that will draw, by the same gates their own components apply: the
  // group is not drawn at all when none will, so an empty flex item never takes
  // a gap in its row.
  const hasMember = () =>
    !!(
      (props.show.ack && !props.alarm.acknowledged && (props.allow?.ack ?? can(me.data, "alarm", "acknowledge"))) ||
      (props.show.clear && props.show.clear.allowed) ||
      (props.show.snooze && snoozeAllowed()) ||
      commandable() ||
      (troubleshootable() && can(me.data, "assistant", "use")) ||
      props.show.timeline
    );
  return (
    <Show when={hasMember()}>
    <div data-alarm-actions class={["relative inline-flex items-center gap-1.5 self-center", { "shrink-0 flex-nowrap": !props.wrap, "max-w-full flex-wrap": !!props.wrap, "justify-end": props.wrap === true }]}>
      <Show when={props.show.ack}>
        <AcknowledgeButton componentId={props.componentId} owner={owner()} alarm={props.alarm} allowed={props.allow?.ack} />
      </Show>
      <Show when={props.show.clear}>
        {(c) => (
          <Show when={c().allowed}>
            <Button square size="xs" icon={Check} label={`Clear alarm ${props.alarm.id}`} title="Clear this alarm" disabled={c().busy} onClick={() => c().onClear()} />
          </Show>
        )}
      </Show>
      <Show when={props.show.snooze}>
        <SnoozeControl componentId={props.componentId} owner={owner()} alarm={props.alarm} surface={props.surface ?? "alarm-actions"} allowed={snoozeAllowed()} />
      </Show>
      <Show when={commandable()}>
        <SendCommandButton componentId={props.componentId} name={props.alarm.component} bound={sendCommand.bound()} derived={sendCommand.derived()} words={props.words} />
      </Show>
      <Show when={troubleshootable()}>{(t) => <TroubleshootButton alarm={t()} words={props.words} />}</Show>
      <Show when={props.show.timeline}>{(tl) => tl().button(props.alarm.id, props.alarm.message ?? "")}</Show>
    </div>
    </Show>
  );
}

export function AlarmQuickActions(props: {
  componentId: string;
  systemId?: string;
  alarm: AlarmActionsAlarm & { acknowledged_by?: string; acknowledged_at?: string };
  surface: string;
  // A cleared alarm: who acknowledged it, and nothing left to press.
  cleared?: boolean;
}): JSX.Element {
  const me = useMe();
  const owner = (): AlarmOwner | undefined => (props.systemId ? { kind: "system", id: props.systemId } : undefined);
  const PLACE = "inline-flex size-6 items-center justify-center";
  return (
    <div data-alarm-actions data-testid="alarm-controls" class="relative inline-flex shrink-0 items-center gap-1.5">
      <span data-slot="acknowledge" class={PLACE}>
        <Show when={props.alarm.acknowledged} fallback={<Show when={!props.cleared}><AcknowledgeButton compact componentId={props.componentId} owner={owner()} alarm={props.alarm} /></Show>}>
          <AcknowledgedMark by={props.alarm.acknowledged_by} at={props.alarm.acknowledged_at} />
        </Show>
      </span>
      <span data-slot="snooze" class={PLACE}>
        <Show when={!props.cleared}>
          <SnoozeControl compact componentId={props.componentId} owner={owner()} alarm={props.alarm} surface={props.surface} allowed={can(me.data, "alarm", "snooze")} />
        </Show>
      </span>
    </div>
  );
}
