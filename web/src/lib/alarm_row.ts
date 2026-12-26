import { isSystemAlarm, memberWords, type Alarm } from "./alarms";
import type { AlarmRoot } from "./caused";

// RowAlarm is one alarm as the console's alarm rows read it (#3671), whatever
// read it came from: the fleet's queue, a component's alarms, or a system's
// health report.
export type RowAlarm = {
  id: string;
  severity: string;
  message: string;
  instance?: string;
  // What a system's alarm is about: the members it names, by label (#3756).
  members?: string;
  raisedAt: string;
  clearedAt?: string | null;
  // What it is on. Its actions are written to the component, or to the system
  // where it is on a system; component is then that system's name, where the
  // row has to say it.
  component: string;
  componentId: string | null;
  systemId?: string;
  acknowledged: boolean;
  acknowledgedAt?: string | null;
  acknowledgedBy?: string;
  snoozedUntil?: string | null;
  snoozedBy?: string;
  // Another alarm caused this one, and which (null where the reader may not
  // open it).
  caused: boolean;
  root: AlarmRoot | null;
};

// rowOfAlarm is an alarm record as a row.
export function rowOfAlarm(a: Alarm): RowAlarm {
  const sys = isSystemAlarm(a);
  return {
    id: a.id,
    severity: a.severity,
    message: a.message,
    instance: a.instance,
    members: sys ? memberWords(a.slots) : undefined,
    raisedAt: a.raised_at,
    clearedAt: a.cleared_at,
    component: (sys ? a.system : a.component) ?? "",
    componentId: sys ? null : a.component_id,
    systemId: sys ? a.system_id : undefined,
    acknowledged: !!a.acknowledged,
    acknowledgedAt: a.acknowledged_at,
    acknowledgedBy: a.acknowledged_by,
    snoozedUntil: a.snoozed_until,
    snoozedBy: a.snoozed_by,
    caused: !!a.caused,
    root: a.root_alarm ?? null,
  };
}

// alarmOfRow is a row as an alarm record, for the side panel to open on before
// its own read answers: only what the row knows.
export function alarmOfRow(r: RowAlarm): Alarm {
  return {
    id: r.id,
    owner_kind: r.componentId ? "component" : "system",
    severity: r.severity,
    message: r.message,
    instance: r.instance || undefined,
    raised_at: r.raisedAt,
    cleared_at: r.clearedAt ?? undefined,
    active: !r.clearedAt,
    component: r.componentId ? r.component : "",
    component_id: r.componentId ?? "",
    system: r.componentId ? undefined : r.component,
    system_id: r.systemId,
    acknowledged: r.acknowledged,
    acknowledged_at: r.acknowledgedAt ?? undefined,
    acknowledged_by: r.acknowledgedBy || undefined,
    snoozed_until: r.snoozedUntil ?? undefined,
    snoozed_by: r.snoozedBy || undefined,
    caused: r.caused,
    root_alarm: r.root ?? undefined,
  } as Alarm;
}
