import { entityLabel } from "../lib/entities";
import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import type { UpstreamComponentBody } from "../api/api.gen";
import { can, useMe } from "../lib/auth";
import { componentAlarmsLive, isSystemAlarm, slotMember, systemAlarmsLive, type Alarm, type AlarmSlot } from "../lib/alarms";
import { withBase } from "../lib/base";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { drawerHref } from "../lib/drawer_address";
import { fmtTime } from "../lib/format";
import { pathOf } from "../lib/location_path";
import { useRead } from "../lib/read";
import { endHref } from "../lib/relationships";
import { useSeverity } from "../lib/severity";
import AlarmActions from "./AlarmActions";
import AlarmDuration from "./AlarmDuration";
import AlarmInstance from "./AlarmInstance";
import AlarmTimeline from "./AlarmTimeline";
import KVStacked from "./KVStacked";
import LocationPath from "./LocationPath";
import RelatedList from "./RelatedList";
import SeverityBadge from "./SeverityBadge";
import { SnoozedBadge } from "./SnoozeButton";
import Time from "./Time";
import WhyNotGrouped from "./WhyNotGrouped";

// AlarmDetail (#3671) is an alarm in the side panel, the same from the Alarms
// page and from the Alarms box on a system's or a component's page: what it says
// in full, every action, what it is on, the rule that raised it, what caused it
// and its timeline. A row says one line of this.
//
// It opens on what the row knew, reads the alarm's own record, and reads it
// again when the alarm's component or system changes, so one that clears says so
// here while it is open, and a row from a system's health report gains its rule.

// alarmTitle is the panel's title: what the alarm says, in full.
export const alarmTitle = (a: Alarm): JSX.Element => (
  <span data-testid="alarm-full-message" class="block whitespace-normal break-words">{a.message}<AlarmInstance instance={a.instance} /></span>
);

// ruleHrefOf is where the rule that raised an alarm opens: its catalog's
// page, by the rule's uuid when the alarm carries it, else its name (#3329).
const ruleHrefOf = (a: Alarm, name: string) =>
  drawerHref(a.raised_by_rule_kind === "system_event_rule" ? "system_event_rule" : "event_rule", a.raised_by_rule_id || name);

// A cleared alarm has nothing left to acknowledge; a snooze still applies, since
// it is stored on the owner and dedup key and quiets a flapping one.
const OPEN_ACTIONS = { ack: true, snooze: true, troubleshoot: true, command: true };
const CLEARED_ACTIONS = { snooze: true, troubleshoot: true };

const Name = (p: { href?: string; children: JSX.Element }) => (
  <Show when={p.href} fallback={<span class="font-data text-xs">{p.children}</span>}>
    {(href) => <a href={withBase(href())} class="link font-data text-xs">{p.children}</a>}
  </Show>
);

// upstreams names the components the alarm's rule read through, each linked
// when the reader may view it (it has an id then), plain text when not.
const upstreams = (list: UpstreamComponentBody[] | null | undefined, testid: string): JSX.Element => (
  <span data-testid={testid} class="flex flex-wrap gap-x-3 gap-y-1">
    <For each={list ?? []}>{(r) => <Name href={r.id ? endHref("component", r.id) : undefined}>{entityLabel({ label: r.label, name: r.name })}</Name>}</For>
  </span>
);

// slotsOf is each slot a system's alarm names and what is in it, linked when the
// reader may open it. A member in no slot says so.
const slotsOf = (list: AlarmSlot[] | null | undefined): JSX.Element => (
  <span class="flex flex-wrap gap-x-3 gap-y-1 font-data text-xs">
    <For each={list ?? []}>
      {(s) => {
        const member = slotMember(s);
        const href = s.component_id ? `/components/${s.component_id}` : s.system_id ? `/systems/${s.system_id}` : undefined;
        return (
          <span>
            <Show when={s.slot} fallback={<Show when={member} fallback="not in a slot"><Name href={href}>{member}</Name> (not in a slot)</Show>}>
              {s.slot}<Show when={member}> (<Name href={href}>{member}</Name>)</Show>
            </Show>
          </span>
        );
      }}
    </For>
  </span>
);

export default function AlarmDetail(props: {
  alarm: Alarm;
  // Its slot in the system whose page it was opened from ("Main Display, below
  // its quorum").
  where?: string;
  surface: string;
}): JSX.Element {
  const scale = useSeverity();
  const me = useMe();
  const now = createClock(CLOCK_TICK_MS);
  const sys = () => isSystemAlarm(props.alarm);
  // A failed read leaves what the row knew.
  const onComponent = useRead(componentAlarmsLive, () => !sys() && !!props.alarm.component_id && ([props.alarm.component_id] as const), { retry: false });
  const onSystem = useRead(systemAlarmsLive, () => sys() && !!props.alarm.system_id && ([props.alarm.system_id] as const), { retry: false });
  // The record in place of the row, with the row's place and systems, which the
  // record never carries. Nothing else is kept from the row: a field the record
  // leaves out (a snooze, a cause) is one the alarm no longer has. Once read it
  // is kept, for an old alarm that clears and leaves the list.
  const record = createMemo<Alarm | undefined>((prev) => (sys() ? onSystem.data : onComponent.data)?.find((x) => x.id === props.alarm.id) ?? prev);
  const a = createMemo<Alarm>(() => {
    const { above, systems, system_ids } = props.alarm;
    const r = record();
    return r ? { above, systems, system_ids, ...r } : props.alarm;
  });
  const root = () => a().root_alarm;
  // The rule that linked it to its cause, by name; gone once that rule is deleted.
  const through = () => (a().cause?.rule ? a().cause : undefined);

  return (
    <div data-testid="alarm-detail" class="flex flex-col gap-4">
      <div class="flex">
        <AlarmActions componentId={a().component_id} systemId={sys() ? a().system_id : undefined} alarm={a()} surface={props.surface} wrap="start" words show={a().cleared_at ? CLEARED_ACTIONS : OPEN_ACTIONS} />
      </div>
      <div class="grid grid-cols-2 gap-3 text-sm">
        <KVStacked
          label="Severity"
          value={
            <span class="flex flex-wrap items-center gap-2">
              <SeverityBadge name={a().severity} />
              <Show when={scale().effect(a().severity) === "none"}><span class="text-[11px] text-faint" data-testid="alarm-no-effect">does not affect health</span></Show>
            </span>
          }
        />
        <KVStacked label="Raised" value={<span class="text-xs"><Time iso={a().raised_at} now={now()} /></span>} />
        <Show when={a().cleared_at}>{(at) => <KVStacked label="Cleared" value={<span class="tnum text-xs">{fmtTime(at())}</span>} />}</Show>
        <Show when={a().cleared_at}><KVStacked label="Lasted" value={<AlarmDuration alarm={a()} class="text-xs" />} /></Show>
        <Show
          when={sys()}
          fallback={<div class="col-span-2"><KVStacked label="Component" value={<Name href={a().component_id ? `/components/${a().component_id}` : undefined}>{a().component}</Name>} /></div>}
        >
          <div class="col-span-2"><KVStacked label="System" value={<Name href={a().system_id ? `/systems/${a().system_id}` : undefined}>{a().system}</Name>} /></div>
          <Show when={(a().slots ?? []).length > 0}><KVStacked label="Slots" value={slotsOf(a().slots)} /></Show>
        </Show>
        <Show when={(a().managed_by ?? []).length > 0}>
          <div class="col-span-2">
            <KVStacked label="Managed by" value={upstreams(a().managed_by, "alarm-managed-by")} />
          </div>
        </Show>
        <Show when={(a().scheduled_by ?? []).length > 0}>
          <div class="col-span-2">
            <KVStacked label="Scheduled by" value={upstreams(a().scheduled_by, "alarm-scheduled-by")} />
          </div>
        </Show>
        <Show when={props.where}>{(w) => <KVStacked label="Slot" value={<span class="text-xs">{w()}</span>} />}</Show>
        <Show when={!sys() && (a().systems ?? []).length > 0}>
          <KVStacked label={a().systems!.length === 1 ? "System" : "Systems"} value={<span class="flex flex-wrap gap-x-2">{a().systems!.map((name, i) => <Name href={a().system_ids?.[i] ? `/systems/${a().system_ids![i]}` : undefined}>{name}</Name>)}</span>} />
        </Show>
        <Show when={(a().above ?? []).length > 0}>
          <div class="col-span-2"><KVStacked label="Location" value={<LocationPath steps={pathOf(undefined, a())} data-testid="alarm-location" linkClass="link" class="text-xs" />} /></div>
        </Show>
        <Show when={a().raised_by_rule}>
          {(rule) => <KVStacked label={a().raised_by_rule_kind === "system_event_rule" ? "Raised by system rule" : "Raised by rule"} value={<Name href={ruleHrefOf(a(), rule())}>{rule()}</Name>} />}
        </Show>
        <Show when={a().acknowledged}>
          <KVStacked label="Acknowledged" value={<span class="text-xs">{[a().acknowledged_by && `by ${a().acknowledged_by}`, a().acknowledged_at && fmtTime(a().acknowledged_at!)].filter(Boolean).join(", ") || "yes"}</span>} />
        </Show>
        <Show when={a().snoozed_until}><KVStacked label="Snoozed" value={<SnoozedBadge alarm={a()} />} /></Show>
        {/* What caused it. A cause the reader may not open has no id: its
            component's label (its name when it has none), as plain text (ADR-3869). */}
        <Show when={a().caused}>
          <KVStacked label="Caused by" value={
            <span data-testid="alarm-root" class="text-xs">
              <Show when={root()} fallback="an upstream outage">
                {(r) => (
                  <Show
                    when={r().id}
                    fallback={<>an alarm on {r().component_label || r().component}</>}
                  >
                    {r().message || "the system's alarm"}
                    <Show when={r().component_id}>{" on "}<Name href={`/components/${r().component_id}`}>{r().component_label || r().component}</Name></Show>
                  </Show>
                )}
              </Show>
              <Show when={through()}>
                {(c) => (
                  <span data-testid="alarm-rule">
                    {", through "}
                    <Name href={can(me.data, "rule", "read") && c().rule_id ? drawerHref("correlation_rule", c().rule_id!) : undefined}>{c().rule_label || c().rule}</Name>
                  </span>
                )}
              </Show>
            </span>
          } />
        </Show>
        <Show when={a().caused && a().cause?.rule ? a().cause : undefined}>
          {(c) => <KVStacked label="Grouped by" value={<span class="text-xs">{c().rule_label || c().rule}{c().pair ? `: ${c().pair!.event.sample_key} under ${c().pair!.related_event.sample_key}` : ""}</span>} />}
        </Show>
        <Show when={a().promoted_at ? root() : undefined}>
          {(r) => <KVStacked label="Was caused by" value={<span class="text-xs">{r().component_label || r().component || r().message}, still failing after it cleared</span>} />}
        </Show>
      </div>
      <RelatedList related={a().related} />
      {/* A system's alarm has no such read, and a caused or cleared one nothing to explain. */}
      <Show when={!sys() && a().component_id && !a().caused && !a().cleared_at}>
        <WhyNotGrouped alarm={a()} />
      </Show>
      {/* The history route is a component's; a system's alarm has none yet. */}
      <Show when={!sys() && a().component_id}>
        <KVStacked label="Timeline" value={<AlarmTimeline component={a().component_id} alarmId={a().id} label={`Timeline of ${a().message}`} />} />
      </Show>
    </div>
  );
}
