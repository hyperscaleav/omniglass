import { query } from "@solidjs/router";
import { api } from "../api/client";
import type {
  CreateServiceScheduleInputBody,
  DateHours,
  EffectiveServiceScheduleOutputBody,
  ServiceScheduleAssignmentBody,
  ServiceScheduleBody,
  ServiceScheduleCandidateBody,
  ServiceScheduleSourceBody,
  Span,
  UpdateServiceScheduleInputBody,
  Week,
} from "../api/api.gen";
import type { CatalogNameRef } from "./catalog_key";
import type { ResolvedSource } from "./cascade";
import { entityNameError } from "./names";

// The service schedule catalog (#4172): named open hours, a time zone, and the
// dates that differ. A schedule is assigned to the platform, a location or a
// system; the closest assignment wins. This file is the data layer and the pure
// helpers (summary, draft, check) the catalog page and the assignment panels share.

export type ServiceSchedule = ServiceScheduleBody;
export type EffectiveServiceSchedule = EffectiveServiceScheduleOutputBody;
export type ServiceScheduleCandidate = ServiceScheduleCandidateBody;
export type OwnerKind = "location" | "system";

export const WEEKDAYS = [
  { key: "monday", short: "Mon", long: "Monday" },
  { key: "tuesday", short: "Tue", long: "Tuesday" },
  { key: "wednesday", short: "Wed", long: "Wednesday" },
  { key: "thursday", short: "Thu", long: "Thursday" },
  { key: "friday", short: "Fri", long: "Friday" },
  { key: "saturday", short: "Sat", long: "Saturday" },
  { key: "sunday", short: "Sun", long: "Sunday" },
] as const;
export type WeekdayKey = (typeof WEEKDAYS)[number]["key"];

const spanText = (s: Span) => `${s.from} to ${s.to}`;
const isAllDay = (spans: Span[]) => spans.length === 1 && spans[0].from === "00:00" && spans[0].to === "24:00";
const hoursText = (spans: Span[]) => (isAllDay(spans) ? "all day" : spans.map(spanText).join(" and "));

// hoursSummary is the week in one line: days that share their hours and sit side by side are joined.
export function hoursSummary(week: Week | undefined | null): string {
  const days = WEEKDAYS.map((d) => ({ short: d.short, spans: week?.[d.key] ?? [] }));
  const open = days.filter((d) => d.spans.length > 0);
  if (open.length === 0) return "Closed";
  const text = (d: { spans: Span[] }) => hoursText(d.spans);
  if (open.length === 7 && open.every((d) => text(d) === text(open[0]))) return `Every day${isAllDay(open[0].spans) ? ", " : " "}${text(open[0])}`;
  const parts: string[] = [];
  let i = 0;
  while (i < days.length) {
    if (days[i].spans.length === 0) {
      i++;
      continue;
    }
    let j = i;
    while (j + 1 < days.length && days[j + 1].spans.length > 0 && text(days[j + 1]) === text(days[i])) j++;
    const name = j === i ? days[i].short : j === i + 1 ? `${days[i].short}, ${days[j].short}` : `${days[i].short} to ${days[j].short}`;
    parts.push(`${name} ${text(days[i])}`);
    i = j + 1;
  }
  return parts.join(", ");
}

// ---- the form's draft ----

export type DraftDate = { date: string; hours: Span[] };
export type ScheduleDraft = {
  name: string;
  label: string;
  time_zone: string;
  weekly: Record<WeekdayKey, Span[]>;
  dates: DraftDate[];
};

export function emptyScheduleDraft(): ScheduleDraft {
  return { name: "", label: "", time_zone: "", weekly: { monday: [], tuesday: [], wednesday: [], thursday: [], friday: [], saturday: [], sunday: [] }, dates: [] };
}

export function draftFromSchedule(s: ServiceSchedule): ScheduleDraft {
  const d = emptyScheduleDraft();
  d.name = s.name;
  d.label = s.label ?? "";
  d.time_zone = s.time_zone;
  for (const w of WEEKDAYS) d.weekly[w.key] = (s.weekly[w.key] ?? []).map((x) => ({ ...x }));
  d.dates = (s.dates ?? []).map((x) => ({ date: x.date, hours: (x.hours ?? []).map((h) => ({ ...h })) }));
  return d;
}

function weekBody(d: ScheduleDraft): Week {
  const w: Week = {};
  for (const day of WEEKDAYS) if (d.weekly[day.key].length > 0) w[day.key] = d.weekly[day.key].map((x) => ({ from: x.from, to: x.to }));
  return w;
}

function datesBody(d: ScheduleDraft): DateHours[] {
  return d.dates.map((x) => (x.hours.length > 0 ? { date: x.date, hours: x.hours.map((h) => ({ from: h.from, to: h.to })) } : { date: x.date }));
}

export function scheduleCreateBody(d: ScheduleDraft): CreateServiceScheduleInputBody {
  const body: CreateServiceScheduleInputBody = { name: d.name, time_zone: d.time_zone, weekly: weekBody(d), dates: datesBody(d) };
  if (d.label.trim()) body.label = d.label.trim();
  return body;
}

// scheduleUpdateBody sends only what changed; the week and the dates go whole, as the server replaces them whole.
export function scheduleUpdateBody(d: ScheduleDraft, was: ServiceSchedule): UpdateServiceScheduleInputBody {
  const body: UpdateServiceScheduleInputBody = {};
  if (d.name !== was.name) body.name = d.name;
  if (d.label.trim() !== (was.label ?? "")) body.label = d.label.trim();
  if (d.time_zone !== was.time_zone) body.time_zone = d.time_zone;
  const week = weekBody(d);
  if (JSON.stringify(week) !== JSON.stringify(weekBody(draftFromSchedule(was)))) body.weekly = week;
  const dates = datesBody(d);
  if (JSON.stringify(dates) !== JSON.stringify(datesBody(draftFromSchedule(was)))) body.dates = dates;
  return body;
}

// ---- checks (the server judges every write; these say why before sending) ----

const TIME_RE = /^([01]\d|2[0-3]):[0-5]\d$/;

export function validTimeZone(zone: string): boolean {
  if (!zone || zone === "Local") return false;
  try {
    new Intl.DateTimeFormat("en-US", { timeZone: zone });
    return true;
  } catch {
    return false;
  }
}

export function validDate(date: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) return false;
  const t = new Date(`${date}T00:00:00Z`);
  return !Number.isNaN(t.getTime()) && t.toISOString().slice(0, 10) === date;
}

// spansError says what is wrong with one day's hours, or null.
export function spansError(spans: Span[]): string | null {
  for (const s of spans) {
    if (!TIME_RE.test(s.from)) return "Use a 24-hour time such as 09:00.";
    if (!TIME_RE.test(s.to) && s.to !== "24:00") return "Use a 24-hour time such as 17:00, or 24:00 for the end of the day.";
    if (s.from >= s.to) return "Closing time must be after opening time.";
  }
  const sorted = [...spans].sort((a, b) => (a.from < b.from ? -1 : a.from > b.from ? 1 : 0));
  for (let i = 1; i < sorted.length; i++) if (sorted[i].from < sorted[i - 1].to) return "Hours overlap.";
  return null;
}

// The keys are name, time_zone, a weekday, and "date:<index>".
export type ScheduleErrors = Record<string, string>;

export function validateScheduleDraft(d: ScheduleDraft, existing: ServiceSchedule[], editing?: string): ScheduleErrors {
  const e: ScheduleErrors = {};
  if (!d.name) e.name = "A name is required.";
  else {
    const bad = entityNameError(d.name);
    if (bad) e.name = bad;
    else if (d.name !== editing && existing.some((x) => x.name === d.name)) e.name = "A schedule with this name already exists.";
  }
  if (!validTimeZone(d.time_zone)) e.time_zone = "Pick a time zone from the list, such as America/Denver.";
  for (const day of WEEKDAYS) {
    const bad = spansError(d.weekly[day.key]);
    if (bad) e[day.key] = bad;
  }
  const seen = new Set<string>();
  d.dates.forEach((x, i) => {
    if (!validDate(x.date)) e[`date:${i}`] = "Pick a real date.";
    else if (seen.has(x.date)) e[`date:${i}`] = "List a date once.";
    else {
      const bad = spansError(x.hours);
      if (bad) e[`date:${i}`] = bad;
    }
    seen.add(x.date);
  });
  return e;
}

// ---- where it comes from ----

// sourceOf turns the server's source into the shared cascade tooltip's shape.
// `viewing` is the kind of page asking, so "this system" is said only on a system.
export function sourceOf(src: Pick<ServiceScheduleSourceBody, "kind" | "id" | "name" | "label">, viewing: "location" | "system" | "component", here?: boolean): ResolvedSource {
  return { kind: src.kind, id: src.id, name: src.name, label: src.label, here: !!here && src.kind === viewing };
}

export function assignedToLabel(c: { owner_kind: string; owner_name?: string; owner_label?: string }): string {
  if (c.owner_kind === "platform") return "Platform";
  const name = c.owner_label || c.owner_name;
  if (name) return name;
  return c.owner_kind === "system" ? "A system you cannot open" : "A location you cannot open";
}

// ---- the wire ----

export async function listServiceSchedules(): Promise<ServiceSchedule[]> {
  const { data, error } = await api.GET("/service-schedules");
  if (error) throw error;
  return (data?.service_schedules ?? []) as ServiceSchedule[];
}
export const serviceSchedulesQuery = query(listServiceSchedules, "service-schedules");

export async function createServiceSchedule(body: CreateServiceScheduleInputBody): Promise<ServiceSchedule> {
  const { data, error } = await api.POST("/service-schedules", { body });
  if (error) throw error;
  return data as ServiceSchedule;
}

export async function updateServiceSchedule(ref: CatalogNameRef, body: UpdateServiceScheduleInputBody): Promise<ServiceSchedule> {
  const { data, error } = await api.PATCH("/service-schedules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } }, body });
  if (error) throw error;
  return data as ServiceSchedule;
}

export async function deleteServiceSchedule(ref: CatalogNameRef): Promise<void> {
  const { error } = await api.DELETE("/service-schedules/{namespace}/{name}", { params: { path: { namespace: ref.namespace, name: ref.name } } });
  if (error) throw error;
}

export async function getEffectiveServiceSchedule(kind: OwnerKind, name: string): Promise<EffectiveServiceSchedule> {
  const { data, error } =
    kind === "location"
      ? await api.GET("/locations/{name}/effective-service-schedule", { params: { path: { name } } })
      : await api.GET("/systems/{name}/effective-service-schedule", { params: { path: { name } } });
  if (error) throw error;
  return data as EffectiveServiceSchedule;
}
export const effectiveServiceScheduleQuery = query(getEffectiveServiceSchedule, "effective-service-schedule");

export async function setServiceSchedule(kind: OwnerKind, name: string, serviceSchedule: string): Promise<void> {
  const body = { service_schedule: serviceSchedule };
  const { error } =
    kind === "location"
      ? await api.PUT("/locations/{name}/service-schedule", { params: { path: { name } }, body })
      : await api.PUT("/systems/{name}/service-schedule", { params: { path: { name } }, body });
  if (error) throw error;
}

export async function removeServiceSchedule(kind: OwnerKind, name: string): Promise<void> {
  const { error } =
    kind === "location"
      ? await api.DELETE("/locations/{name}/service-schedule", { params: { path: { name } } })
      : await api.DELETE("/systems/{name}/service-schedule", { params: { path: { name } } });
  if (error) throw error;
}

// The platform's own assignment: the schedule every location and system uses
// when nothing nearer names one.
export async function getPlatformServiceSchedule(): Promise<ServiceScheduleAssignmentBody> {
  const { data, error } = await api.GET("/platform/service-schedule");
  if (error) throw error;
  return data as ServiceScheduleAssignmentBody;
}
export const platformServiceScheduleQuery = query(getPlatformServiceSchedule, "platform-service-schedule");

export async function setPlatformServiceSchedule(serviceSchedule: string): Promise<void> {
  const { error } = await api.PUT("/platform/service-schedule", { body: { service_schedule: serviceSchedule } });
  if (error) throw error;
}
