import type { FleetHealth } from "./health";
import type { EffectiveSlot } from "./system_slots";
import type { System } from "./systems";
import { describeError } from "./format";
import { entityLabel } from "./entities";
import { PLATFORM_SYSTEM_TYPE } from "./outline";

// Slots that hold systems (#3645). A slot holds components or systems, never
// both. Any system the person may write can fill one (#3636), not only this
// system's own children. Pure: which children a slot can be offered
// and which one is in it are facts an operator would dispute, so they are
// tested without a DOM.

export const holdsSystems = (r: { holds?: string }): boolean => r.holds === "systems";

// componentSlots is the slots a component can fill: every surface that places a
// component offers these alone.
export const componentSlots = <T extends { holds?: string }>(slots: T[]): T[] => slots.filter((r) => !holdsSystems(r));

// offeredChildren is the systems a slot can be given: any system but this one,
// built to a standard the slot accepts (any, where it names none), and in none
// of this system's slots yet. The server refuses a loop of members. The health read says which are in a slot by id; until it
// answers, the slots' own names do.
export function offeredChildren(system: string, slot: EffectiveSlot, slots: EffectiveSlot[], systems: System[], health: FleetHealth | undefined): System[] {
  // The platform system neither fills a slot nor takes a fill: the server refuses both.
  const isPlatform = (s: System) => s.system_type === PLATFORM_SYSTEM_TYPE;
  if (systems.some((s) => (s.id === system || s.name === system) && isPlatform(s))) return [];
  const accepted = slot.accepted_standards ?? [];
  const held = new Set((health?.members ?? []).filter((m) => m.kind === "system" && m.slot).map((m) => m.id));
  const names = new Set(health ? [] : slots.filter(holdsSystems).flatMap((r) => r.assigned_to ?? []));
  return systems
    .filter((s) => s.id !== system && s.name !== system && !isPlatform(s) && !held.has(s.id) && !names.has(s.name))
    .filter((s) => !accepted.length || (!!s.standard && accepted.includes(s.standard)))
    .sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
}

// childChangeable is whether the person may change a child system. Filling a
// slot changes the child as well as the system it is in, so without this the
// server refuses the write; the fleet's own read says it, child by child.
export const childChangeable = (s: Pick<System, "actions"> | undefined): boolean => !!s?.actions?.includes("update");

// childInSlot is the id of the system a slot names: names repeat across places,
// so the link and the way out of the slot go by id. The health read names it by
// id; until it answers, a child of this system wins, then the one system in the
// fleet with the name. Two elsewhere with it name none, so no chip links to or
// takes out the wrong one.
export function childInSlot(system: string, slot: string, name: string, systems: System[], health: FleetHealth | undefined): string | undefined {
  return (health?.members ?? []).find((m) => m.kind === "system" && m.slot === slot && m.name === name)?.id
    ?? systems.find((s) => s.parent_id === system && s.name === name)?.id
    ?? onlyNamed(systems, name)?.id;
}

// onlyNamed is the one system with this name, or none when no system or more
// than one has it: a name is unique only within its placement, so a second
// match would be a guess.
function onlyNamed(systems: System[], name: string): System | undefined {
  const named = systems.filter((s) => s.name === name);
  return named.length === 1 ? named[0] : undefined;
}

// childRefusal is the server's refusal in words. It names both systems where it
// can; a bare "forbidden" names nothing, so this says what it means here.
export function childRefusal(e: unknown): string {
  const o = e as { status?: number; detail?: string } | null | undefined;
  if (o?.status === 403 && (!o.detail || o.detail === "forbidden")) {
    return "You may not change both this system and the child system, so the slot stays as it was.";
  }
  return describeError(e);
}
