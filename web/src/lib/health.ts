import { api } from "../api/client";
import type { FleetHealthOutputBody, HealthSlotBody, HealthTransitionBody } from "../api/api.gen";
import { rangeQuery, type TimeRange } from "./time_range";
import { query } from "@solidjs/router";
import { keyPrefix } from "./read";
import { liveRead } from "./live";

// The health data layer: thin typed wrappers over the generated client plus the
// pure read-time derivations the console renders.
//
// The model, end to end, because every surface here is a view of it:
//
//   an ALARM impairs its COMPONENT's own health wholesale (#626: no longer
//   per named capability)
//   -> a SLOT carries a QUORUM; when too few assigned components currently
//      occupy it (their own health is not outage; degraded still occupies),
//      the slot is IMPAIRED
//   -> an impaired slot contributes its IMPACT (outage, degraded, or none)
//      UNLESS it belongs to a CHOICE (#626: an exclusive-or group, such as an
//      all-in-one alternate versus a component-built one) whose best-satisfied
//      alternate is a different one; the slot's own ACTIVE flag says so, and
//      its impaired/short/spare figures are then read-only trivia, not part
//      of why the system is what it is
//   -> a SYSTEM takes the worst contribution among its ACTIVE slots
//   -> a LOCATION takes the worst health among the systems placed beneath it
//
// The health is never computed here: the server sends it, and the console shows
// the chain that produced it. Recomputing it in the browser is exactly how a
// console starts disagreeing with the API it reads. The same discipline applies
// to ACTIVE: rendering a slot's impaired figure without checking it first is
// exactly the contradiction the field exists to prevent (a badge over an
// impaired list that flatly disagrees with it), so every derivation below
// filters through activeSlots rather than the raw list.

export type HealthState = "healthy" | "incomplete" | "degraded" | "outage";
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

// A component's health report (#3102): its own health and, while impacted, the
// root of the upstream outage behind it, which the header names.
export async function componentHealth(name: string): Promise<FleetHealth> {
  const { data, error } = await api.GET("/components/{name}/health", { params: { path: { name } } });
  if (error) throw error;
  return data as FleetHealth;
}

export const componentHealthQuery = query(componentHealth, "component-health");

export const locationHealthQuery = query(locationHealth, LOCATION_HEALTH_PREFIX);

export async function locationHealth(name: string): Promise<FleetHealth> {
  const { data, error } = await api.GET("/locations/{name}/health", { params: { path: { name } } });
  if (error) throw error;
  return data as FleetHealth;
}

// healthOf narrows whatever the API sent to the four states the console knows.
// Anything else (an unread query, a state a newer server introduces) is null, which
// the badge renders as unknown rather than guessing.
export function healthOf(v: string | null | undefined): HealthState | null {
  return v === "healthy" || v === "incomplete" || v === "degraded" || v === "outage" ? v : null;
}

// Worst wins, everywhere: a slot over its system, a system over its location.
// The order is the severity ranking, matching internal/health's HealthState enum
// exactly. incomplete sits between healthy and degraded: a commissioning gap is
// worth surfacing above a clean system and worth burying under anything that is
// actually broken.
const RANK: Record<HealthState, number> = { healthy: 0, incomplete: 1, degraded: 2, outage: 3 };

export function healthRank(v: HealthState): number {
  return RANK[v];
}

export function worstHealth(list: (string | null | undefined)[]): HealthState | null {
  let worst: HealthState | null = null;
  for (const raw of list) {
    const v = healthOf(raw);
    if (v && (!worst || RANK[v] > RANK[worst])) worst = v;
  }
  return worst;
}

// One health as a glyph's hue (#1071, #1074): the outline's slots and the
// map's icons. Healthy wears the muted tier, so a room or a fleet of healthy
// glyphs reads calm and the one amber glyph does not.
export const HEALTH_HUE: Record<HealthState, string> = {
  healthy: "text-healthy",
  incomplete: "text-incomplete",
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

// quorumLabel reads the slot's fill against what it wants, in the API's own terms:
// how many assigned components can still satisfy it, and how many it needs.
export function quorumLabel(r: Pick<HealthSlot, "satisfying" | "quorum">): string {
  return `${r.satisfying} of ${r.quorum} satisfying`;
}

// What an impaired slot means for its system, in words rather than an enum.
export function impactPhrase(impact: string): string {
  if (impact === "outage") return "outage";
  if (impact === "degraded") return "degraded";
  return "no change";
}
