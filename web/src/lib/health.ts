import { api } from "../api/client";
import type { FleetHealthOutputBody, HealthSlotBody, HealthTransitionBody } from "../api/api.gen";
import { rangeQuery, type TimeRange } from "./time_range";
import { query } from "@solidjs/router";
import { keyPrefix } from "./read";
import { liveRead } from "./live";

// The health data layer: thin typed wrappers over the generated client plus the
// pure read-time derivations the console renders.
//
// The model, end to end, because every surface here is a view of it (#3645):
//
//   an ALARM moves the health of the component or system it is on, by its
//   severity level's health effect (a Warning has none)
//   -> a SLOT has too few working or healthy members when fewer than its
//      quorum are. That does nothing on its own: the rules that ship with the
//      product read it and open an alarm on the SYSTEM. A slot with a quorum
//      of 0 is optional, and a slot short of members opens a Warning, which
//      moves no health
//   -> a SYSTEM's health is the worst effect among its own open alarms
//   -> a LOCATION takes the worst health among the systems placed beneath it
//
// The health is never computed here: the server sends it with its reason and
// its root, and the console shows them. Recomputing it in the browser is
// exactly how a console starts disagreeing with the API it reads. A slot in a
// CHOICE (#626) whose alternate was not the one built reads active false: its
// own figures did not move the health, so what reads slots for display filters
// through activeSlots rather than the raw list.

export type HealthState = "healthy" | "degraded" | "outage";
// What an older release recorded: a system short of parts never put in read
// "incomplete". It is no longer a health, so only history is drawn with it.
export type RecordedHealth = HealthState | "incomplete";
export type HealthSlot = HealthSlotBody;
export type HealthTransition = HealthTransitionBody;
export type FleetHealth = FleetHealthOutputBody;

// One cache namespace per arc, so a system and a location that share a name never
// collide.
// The prefixes every system's and location's health share, for a write that moves them all.
export const SYSTEM_HEALTH_PREFIX = "system-health";
export const LOCATION_HEALTH_PREFIX = "location-health";

// A system's report over a range (#2741) is the same query with the range as
// its second argument, so an invalidation of the system (or of every
// system's health) reaches each range it was read over.
export const systemHealthQuery = query(systemHealth, SYSTEM_HEALTH_PREFIX);
// The system page's read: fresh over the tab's stream on the system's topic.
export const systemHealthLive = liveRead(`${SYSTEM_HEALTH_PREFIX}/live`, (name: string) => systemHealth(name), (name) => [`system:${name}`]);
// systemHealthKeys is every read of one system's health, for revalidate.
export const systemHealthKeys = (name: string): string[] => [keyPrefix(systemHealthQuery, name), keyPrefix(systemHealthLive, name)];

// systemHealth reads the system's report; with a range, its history (the
// transitions, carried_in) covers that range, resolved at the read's own clock.
// A bounded start is what makes the read carry carried_in, the health in force
// when the range opened.
export async function systemHealth(name: string, range?: TimeRange): Promise<FleetHealth> {
  const query = range ? rangeQuery(range, Date.now()) : undefined;
  const { data, error } = await api.GET("/systems/{name}/health", { params: { path: { name }, query } });
  if (error) throw error;
  return data as FleetHealth;
}

// The BULK health read (#653). One request carrying the one fact a list's
// health column renders, for every system the caller can see.
//
// Its own cache namespace, deliberately NOT the per-system one: those entries
// hold a full FleetHealth report that the panels read slots and transitions out
// of, and seeding them from this read would put a health-only object behind a
// key whose readers expect the whole report. A write that changes a health
// invalidates both, which is why SYSTEM_HEALTHS_KEY sits beside systemHealthKey
// at every invalidation site.
export const systemHealthsQuery = query(systemHealths, "system-healths");

export async function systemHealths(): Promise<Map<string, string>> {
  const { data, error } = await api.GET("/systems:health");
  if (error) throw error;
  return new Map((data?.systems ?? []).map((v) => [v.system, v.health] as const));
}

// The health of each of the components named, for a list that shows some the fleet view
// has no dot for: a platform, a spare (#4036). ids are uuids with a space between, so the
// same list is the same read. One the caller may not read is not in the answer.
export const componentHealthsQuery = query(componentHealths, "component-healths");
const HEALTHS_ASKED = 200;

export async function componentHealths(ids: string): Promise<Map<string, string>> {
  const all = ids.split(" ");
  const parts = Array.from({ length: Math.ceil(all.length / HEALTHS_ASKED) }, (_, i) => all.slice(i * HEALTHS_ASKED, (i + 1) * HEALTHS_ASKED));
  const answers = await Promise.all(
    parts.map(async (component) => {
      const { data, error } = await api.GET("/components:health", { params: { query: { component } } });
      if (error) throw error;
      return data?.components ?? [];
    }),
  );
  return new Map(answers.flat().map((c) => [c.component, c.health] as const));
}

export const locationHealthQuery = query(locationHealth, LOCATION_HEALTH_PREFIX);

export async function locationHealth(name: string): Promise<FleetHealth> {
  const { data, error } = await api.GET("/locations/{name}/health", { params: { path: { name } } });
  if (error) throw error;
  return data as FleetHealth;
}

// healthOf narrows whatever the API sent to the three states a thing can have now.
// Anything else (an unread query, a state a newer server introduces) is null, which
// the badge renders as unknown rather than guessing.
export function healthOf(v: string | null | undefined): HealthState | null {
  return v === "healthy" || v === "degraded" || v === "outage" ? v : null;
}

// One health as a glyph's hue (#1071, #1074): the outline's slots and the
// map's icons. Healthy wears the muted tier, so a room or a fleet of healthy
// glyphs reads calm and the one amber glyph does not.
export const HEALTH_HUE: Record<HealthState, string> = {
  healthy: "text-healthy",
  degraded: "text-warning",
  outage: "text-error",
};

// healthHue is a glyph that stands for one component. The health wins
// whenever it is known, so the glyph never disagrees with the row showing the
// same health; only an unknown health falls back to the staffing read's down
// (red) or the grey no-data tone.
export function healthHue(v: HealthState | null, down = false): string {
  if (v) return HEALTH_HUE[v];
  return down ? HEALTH_HUE.outage : "text-faint";
}

const slots = (h: FleetHealth | undefined): HealthSlot[] => h?.slots ?? [];

// activeSlots is every slot whose own figures actually counted toward the
// health: unconditional slots (no choice) plus the slot of whichever
// alternate answered its choice. A slot whose alternate LOST reads active
// false; it can still be impaired on its own terms, but rendering that
// impairment as part of "why this system reads what it does" is exactly the
// contradiction active exists to catch, so every other derivation here reads
// through this rather than the raw slots list.
export function activeSlots(h: FleetHealth | undefined): HealthSlot[] {
  return slots(h).filter((r) => r.active);
}

// inactiveSlots is the complement: slots belonging to a choice's alternate
// that lost. Surfaced separately (not silently dropped) so an operator can
// still see what the unbuilt alternate would need, without it reading as a
// current impairment.
export function inactiveSlots(h: FleetHealth | undefined): HealthSlot[] {
  return slots(h).filter((r) => !r.active);
}

// quorumLabel reads the slot's fill against what it needs, in the API's own terms:
// how many assigned members are working, and how many it needs. The healthy count
// is added only where it is lower, since that is when it says something more. A
// quorum of 0 is an optional slot.
export function quorumLabel(r: Pick<HealthSlot, "satisfying" | "quorum"> & Partial<Pick<HealthSlot, "healthy">>): string {
  if (r.quorum === 0) return "Optional";
  const healthy = r.healthy !== undefined && r.healthy < r.satisfying ? `, ${r.healthy} healthy` : "";
  return `${r.satisfying} of ${r.quorum} working${healthy}`;
}

// hiddenCount is how many members of a system the reader may not open: those
// in its slots and those filling none. Each is listed by name (ADR-4472); what
// this answers is whether a count of the components here would be a part one.
export function hiddenCount(h: FleetHealth | undefined): number {
  return activeSlots(h).reduce((sum, r) => sum + (r.hidden ?? 0), 0) + (h?.unopened_members?.length ?? 0);
}
export function hiddenNote(h: FleetHealth | undefined): string {
  const n = hiddenCount(h);
  return n > 0 ? `${n} not visible to you` : "";
}
