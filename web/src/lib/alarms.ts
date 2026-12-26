import { api } from "../api/client";
import type { AlarmBody, AlarmTimelineEntryBody } from "../api/api.gen";
import { compareSeverity, type SeverityLevel } from "./severity";
import { fmtClock, fmtDay } from "./format";
import { durationText } from "./timeline";
import { query } from "@solidjs/router";
import { liveRead } from "./live";
import { keyPrefix } from "./read";

// The alarms data layer: thin typed wrappers over the generated client, plus the
// pure ordering and splitting the panel renders.
//
// An ALARM is raised on a COMPONENT by a firing with a severity, and its level's
// health effect moves that component's own health: an outage level (high and
// above, see lib/severity) is an outage, a degraded level is degraded, and a
// level with no effect (a Warning) moves nothing. A system's health is the worst
// of its own open alarms, and the shipped rules raise one on the system when a
// slot has too few working or healthy components.
//
// Clearing keeps the row: what was wrong and when it was wrong outlives the fix,
// which is the point of the recorded history.

export type Alarm = AlarmBody;

// Both the active set and the recent history come from one route, so one cache
// key covers both and clearing an alarm invalidates a single entry.
// The prefix every component's alarms share, for a write that moves them all.
export const COMPONENT_ALARMS_PREFIX = "component-alarms";

// The alarms read with the component's own health beside them (#934), the
// one its active alarms make. Named under COMPONENT_ALARMS_PREFIX, so whatever
// invalidates every component's alarms refreshes this too; componentAlarmsKeys
// does it for one component.
export type ComponentAlarmsRead = { alarms: Alarm[]; health?: string };

export async function componentAlarmsRead(name: string): Promise<ComponentAlarmsRead> {
  const { data, error } = await api.GET("/components/{name}/alarms", {
    params: { path: { name }, query: { include_cleared: true } },
  });
  if (error) throw error;
  return { alarms: (data?.alarms ?? []) as Alarm[], health: data?.health };
}

export const componentAlarmsReadQuery = query(componentAlarmsRead, `${COMPONENT_ALARMS_PREFIX}/health`);

// componentAlarms reads every alarm on the component, cleared ones included: the
// panel shows what is wrong now above what was recently wrong, and the cleared row
// is how an operator confirms a fix landed.
export async function componentAlarms(name: string): Promise<Alarm[]> {
  const { data, error } = await api.GET("/components/{name}/alarms", {
    params: { path: { name }, query: { include_cleared: true } },
  });
  if (error) throw error;
  return (data?.alarms ?? []) as Alarm[];
}

// systemAlarms is the system's own alarms and its members', open and recently
// cleared, each the full record.
export async function systemAlarms(id: string): Promise<Alarm[]> {
  const { data, error } = await api.GET("/systems/{name}/alarms", { params: { path: { name: id } } });
  if (error) throw error;
  return (data?.alarms ?? []) as Alarm[];
}

export const SYSTEM_ALARMS_PREFIX = "system-alarms";

// Both reads for an alarm's side panel (#3671), which reads again when
// the alarm's component or system changes: an alarm opening or clearing moves it.
export const componentAlarmsLive = liveRead(`${COMPONENT_ALARMS_PREFIX}/live`, componentAlarms, (id) => [`component:${id}`]);
export const systemAlarmsLive = liveRead(`${SYSTEM_ALARMS_PREFIX}/live`, systemAlarms, (id) => [`system:${id}`]);

// componentAlarmsKeys is every read of one component's alarms, for revalidate.
export const componentAlarmsKeys = (name: string): string[] => [keyPrefix(componentAlarmsLive, name), keyPrefix(componentAlarmsReadQuery, name)];

export type RaiseAlarm = {
  // A severity level by name, from the catalog (GET /severity-levels).
  severity: string;
  message?: string;
  dedup_key?: string;
};

export async function raiseAlarm(name: string, body: RaiseAlarm): Promise<Alarm> {
  const { data, error } = await api.POST("/components/{name}/alarms", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Alarm;
}

export async function clearAlarm(name: string, id: string): Promise<void> {
  const { error } = await api.DELETE("/components/{name}/alarms/{id}", { params: { path: { name, id } } });
  if (error) throw error;
}

// An alarm's OWNER (#3200): a component, or a system for a system event rule's
// evaluation over its slots together. A system's alarm has no component
// (component and component_id are empty), so every link and write goes by the
// owner, never by component_id: that would build /components//...
export type AlarmOwner = { kind: "component" | "system"; id: string };
type Owned = { owner_kind?: string; component?: string; component_id?: string; system?: string; system_id?: string };

export const isSystemAlarm = (a: Pick<Owned, "owner_kind">): boolean => a.owner_kind === "system";

export function alarmOwner(a: Owned): AlarmOwner {
  return isSystemAlarm(a) ? { kind: "system", id: a.system_id ?? "" } : { kind: "component", id: a.component_id ?? "" };
}

// alarmOwnerHref is the page the alarm is on: its system's or its component's.
export function alarmOwnerHref(a: Owned): string {
  const o = alarmOwner(a);
  return o.kind === "system" ? `/systems/${o.id}` : `/components/${o.id}`;
}

export function alarmOwnerName(a: Owned): string {
  return (isSystemAlarm(a) ? a.system : a.component) ?? "";
}

// slotWords names the slots a system's alarm is about, each with the member
// the rule evaluated there; a member outside the reader's component:read arrives
// unnamed, and its slot is still named. A component in no slot has no slot name,
// so it reads "(not in a slot)" beside its own name.
export type AlarmSlot = { slot: string; component?: string; component_label?: string; component_id?: string; system?: string; system_label?: string; system_id?: string };
export const slotMember = (s: AlarmSlot): string => s.component_label || s.component || s.system_label || s.system || "";

export function slotWords(slots: AlarmSlot[] | null | undefined): string {
  return (slots ?? []).map((s) => {
    const member = slotMember(s);
    if (!s.slot) return member ? `${member} (not in a slot)` : "not in a slot";
    return member ? `${s.slot} (${member})` : s.slot;
  }).join(", ");
}

// memberWords names what a system's alarm is about (#3756): each member its slots
// name, once. A service is named even to a reader who may not open it.
export function memberWords(slots: AlarmSlot[] | null | undefined): string {
  return [...new Set((slots ?? []).map(slotMember).filter(Boolean))].join(", ");
}

// slotNameWords is the slots by name alone, once each. A member in no slot reads
// "not in a slot", never a blank.
export function slotNameWords(slots: { slot: string }[] | null | undefined): string {
  const names = (slots ?? []).map((s) => s.slot || "not in a slot");
  return [...new Set(names)].join(", ");
}

// ownerOf takes the older form (a component's uuid) or an AlarmOwner.
const ownerOf = (o: string | AlarmOwner): AlarmOwner => (typeof o === "string" ? { kind: "component", id: o } : o);

// alarmVerb posts a verb on an alarm on its owner's route, the component's or
// the system's (#3211), so a system alarm never calls /components//.
async function alarmVerb(o: string | AlarmOwner, id: string, verb: "acknowledge" | "snooze" | "unsnooze", body?: { duration: string }): Promise<Alarm> {
  const owner = ownerOf(o);
  const params = { path: { name: owner.id, id } };
  const sys = owner.kind === "system";
  const { data, error } =
    verb === "snooze"
      ? sys
        ? await api.POST("/systems/{name}/alarms/{id}:snooze", { params, body: body! })
        : await api.POST("/components/{name}/alarms/{id}:snooze", { params, body: body! })
      : verb === "unsnooze"
        ? sys
          ? await api.POST("/systems/{name}/alarms/{id}:unsnooze", { params })
          : await api.POST("/components/{name}/alarms/{id}:unsnooze", { params })
        : sys
          ? await api.POST("/systems/{name}/alarms/{id}:acknowledge", { params })
          : await api.POST("/components/{name}/alarms/{id}:acknowledge", { params });
  if (error) throw error;
  return data as Alarm;
}

// acknowledgeAlarm records that a human has seen this alarm. It is ORTHOGONAL to
// clearing: the alarm stays exactly as raised as it was, no health is recomputed,
// and the owner is exactly as broken afterwards. Acknowledging is not fixing.
export function acknowledgeAlarm(owner: string | AlarmOwner, id: string): Promise<Alarm> {
  return alarmVerb(owner, id, "acknowledge");
}

// unacknowledgedCount is the queue an operator actually works: raised, and nobody
// has looked at it yet. Cleared alarms are excluded because the queue is about
// what still needs somebody, not about the history.
// The snooze (#1318): a bounded silence on the alarm (stored on its
// component and dedup key), not on one row. The console offers four presets inside the
// server's bound of 1m to 7d.
export const SNOOZE_PRESETS: { duration: string; label: string }[] = [
  { duration: "15m", label: "15 minutes" },
  { duration: "1h", label: "1 hour" },
  { duration: "4h", label: "4 hours" },
  { duration: "24h", label: "24 hours" },
];

export function snoozeAlarm(owner: string | AlarmOwner, id: string, duration: string): Promise<Alarm> {
  return alarmVerb(owner, id, "snooze", { duration });
}

export function unsnoozeAlarm(owner: string | AlarmOwner, id: string): Promise<Alarm> {
  return alarmVerb(owner, id, "unsnooze");
}

// snoozedUntilWords words a snooze's deadline as the badge reads it: the
// time alone when it ends today, the day and time when it ends later.
export function snoozedUntilWords(until: string, now: number = Date.now()): string {
  const d = new Date(until);
  const time = fmtClock(until);
  if (d.toDateString() === new Date(now).toDateString()) return `snoozed until ${time}`;
  return `snoozed until ${fmtDay(until, { local: true })} ${time}`;
}

// alarmDuration is how long an alarm was (or has been) raised: raised to
// cleared for a cleared one, raised to now for an open one. The one reading of
// "how long" every alarm surface shows, worded by durationText.
export function alarmDuration(a: { raised_at: string; cleared_at?: string | null }, now: number = Date.now()): number {
  const end = a.cleared_at ? new Date(a.cleared_at).getTime() : now;
  return Math.max(end - new Date(a.raised_at).getTime(), 0);
}

export function alarmDurationText(a: { raised_at: string; cleared_at?: string | null }, now: number = Date.now()): string {
  return durationText(alarmDuration(a, now));
}

export function unacknowledgedCount(list: Alarm[]): number {
  return list.filter((a) => a.active && !a.acknowledged).length;
}

// sortAlarms puts the worst first (by the catalog's rank, unknown names last),
// and the most recent first within a severity, so the line that explains the
// outage is the line the eye lands on. The levels are passed in so the sort stays
// pure; without them every alarm ties on severity and the order is by recency.
export function sortAlarms<T extends { severity: string; raised_at: string }>(list: T[], levels?: SeverityLevel[] | null): T[] {
  const bySeverity = compareSeverity(levels);
  return [...list].sort((a, b) => bySeverity(a.severity, b.severity) || b.raised_at.localeCompare(a.raised_at));
}

// splitAlarms keeps what is wrong now apart from what was wrong: an active alarm is
// one the server has not cleared. Both halves are ordered worst first.
export function splitAlarms(list: Alarm[], levels?: SeverityLevel[] | null): { active: Alarm[]; cleared: Alarm[] } {
  return {
    active: sortAlarms(list.filter((a) => a.active), levels),
    cleared: sortAlarms(list.filter((a) => !a.active), levels),
  };
}

// ---- an alarm's timeline (#950) ---------------------------------------------

export type AlarmTimelineEntry = AlarmTimelineEntryBody;

// Every alarm's timeline shares one prefix, so an acknowledge or a clear can
// refresh whichever timeline is open.
export const ALARM_TIMELINE_PREFIX = "alarm-timeline";
// An open timeline refreshes on its alarm list's cadence.
export const ALARM_TIMELINE_POLL_MS = 5_000;

// ageWords says how long ago, to the second, against one clock (now): "14s
// ago", "2m 14s ago", "2h 3m ago", "3d 4h ago". Seconds stay readable for the
// lines of one fault, which often land seconds apart.
export function ageWords(at: string, now: number): string {
  const s = Math.max(0, Math.floor((now - Date.parse(at)) / 1000));
  if (s < 60) return `${s}s ago`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h ${m % 60}m ago`;
  return `${Math.floor(h / 24)}d ${h % 24}h ago`;
}

// alarmTimeline reads one alarm's history, oldest first: the events that carry
// it (a rule's fire and clear events) merged by time with its audit rows (the
// raise, each acknowledgement, the clear).
export async function alarmTimeline(component: string, id: string): Promise<AlarmTimelineEntry[]> {
  const { data, error } = await api.GET("/components/{name}/alarms/{id}:timeline", {
    params: { path: { name: component, id } },
  });
  if (error) throw error;
  return (data?.entries ?? []) as AlarmTimelineEntry[];
}

export const alarmTimelineQuery = query(alarmTimeline, ALARM_TIMELINE_PREFIX);

const AUDIT_WORDS: Record<string, string> = {
  raise: "raised",
  clear: "cleared",
  acknowledge: "acknowledged",
  snooze: "snoozed",
  unsnooze: "unsnoozed",
  "snooze-end": "snooze ended",
  promote: "promoted to a root",
};

// timelineWhat is an event or audit entry's verb as an operator reads it: an
// event by its type (rule-fired), an audit row by what was done to the
// alarm. A notification is not a sentence (#1413): it reads as a status row,
// its status in the shared NotificationStatusPill.
export function timelineWhat(e: Pick<AlarmTimelineEntry, "kind" | "what">): string {
  return e.kind === "audit" ? (AUDIT_WORDS[e.what] ?? e.what) : e.what;
}

// timelineWho says who, on an event or audit entry: the person who acted,
// else the rule the entry belongs to (the rule wrote the event, or the
// platform acted for it), else the platform itself.
export function timelineWho(e: Pick<AlarmTimelineEntry, "actor" | "rule">): string {
  if (e.actor) return e.actor;
  if (e.rule) return `rule ${e.rule}`;
  return "the platform";
}

// retryNotification re-queues a failed notification for a fresh run of
// attempts (#618): the same message, the same Idempotency-Key.
export async function retryNotification(id: string): Promise<void> {
  const { error } = await api.POST("/notifications/{id}:retry", { params: { path: { id } } });
  if (error) throw error;
}

// The fleet queue (#2333): every active alarm the caller may read, one row each,
// worst first. One key prefix for every filter and page count, so an
// acknowledge or a snooze refreshes whichever queue is open.
export const FLEET_ALARMS_PREFIX = "fleet-alarms";

// The queue polls at the leaf cadence: there is no alarm stream to follow, and
// the ingest tail does not carry rule-derived transitions.
export const FLEET_ALARMS_PAGE = 100;

export type FleetAlarmsQuery = {
  state?: "cleared" | "all";
  severity?: string[];
  location?: string;
  acknowledged?: boolean;
  snoozed?: boolean;
};

export type FleetAlarms = { alarms: Alarm[]; more: boolean };

// fleetAlarms reads the first `pages` pages of the queue in order, following
// next_page_token, so a poll refreshes everything the operator has opened and
// "load more" only raises `pages`.
export async function fleetAlarms(query: FleetAlarmsQuery, pages = 1): Promise<FleetAlarms> {
  const alarms: Alarm[] = [];
  let token: string | undefined;
  for (let i = 0; i < pages; i++) {
    const { data, error } = await api.GET("/alarms", {
      params: {
        query: {
          limit: FLEET_ALARMS_PAGE,
          state: query.state,
          severity: query.severity?.length ? query.severity : undefined,
          location: query.location || undefined,
          acknowledged: query.acknowledged === undefined ? undefined : query.acknowledged ? "true" : "false",
          snoozed: query.snoozed === undefined ? undefined : query.snoozed ? "true" : "false",
          page_token: token,
        },
      },
    });
    if (error) throw error;
    alarms.push(...((data?.alarms ?? []) as Alarm[]));
    token = data?.next_page_token;
    if (!token) return { alarms, more: false };
  }
  return { alarms, more: true };
}

export const fleetAlarmsQuery = query(fleetAlarms, FLEET_ALARMS_PREFIX);
