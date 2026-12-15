import type { FleetHealth } from "./health";
import type { EffectiveSlot } from "./system_slots";
import type { System } from "./systems";
import { describeError } from "./format";
import { entityLabel } from "./entities";

// Slots that hold systems (#3645). A slot holds components or child systems of
// the system it is on, never both. Pure: which children a slot can be offered
// and which one is in it are facts an operator would dispute, so they are
// tested without a DOM.

export const holdsSystems = (r: { holds?: string }): boolean => r.holds === "systems";

// componentSlots is the slots a component can fill: every surface that places a
// component offers these alone.
export const componentSlots = <T extends { holds?: string }>(slots: T[]): T[] => slots.filter((r) => !holdsSystems(r));

// offeredChildren is the child systems a slot can be given: the system's own
// children, built to a standard the slot accepts (any, where it names none),
// and in no slot yet. The health read says which are in a slot by id; until it
// answers, the slots' own names do.
export function offeredChildren(system: string, slot: EffectiveSlot, slots: EffectiveSlot[], systems: System[], health: FleetHealth | undefined): System[] {
  const accepted = slot.accepted_standards ?? [];
  const held = new Set((health?.members ?? []).filter((m) => m.kind === "system" && m.slot).map((m) => m.id));
  const names = new Set(health ? [] : slots.filter(holdsSystems).flatMap((r) => r.assigned_to ?? []));
  return systems
    .filter((s) => s.parent_id === system && !held.has(s.id) && !names.has(s.name))
    .filter((s) => !accepted.length || (!!s.standard && accepted.includes(s.standard)))
    .sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
}

// childChangeable is whether the person may change a child system. Filling a
// slot changes the child as well as the system it is in, so without this the
// server refuses the write; the fleet's own read says it, child by child.
export const childChangeable = (s: Pick<System, "actions"> | undefined): boolean => !!s?.actions?.includes("update");

// childInSlot is the id of the child a slot names: names repeat across places,
// so the link and the way out of the slot go by id.
export function childInSlot(system: string, slot: string, name: string, systems: System[], health: FleetHealth | undefined): string | undefined {
  return (health?.members ?? []).find((m) => m.kind === "system" && m.slot === slot && m.name === name)?.id
    ?? systems.find((s) => s.parent_id === system && s.name === name)?.id;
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
