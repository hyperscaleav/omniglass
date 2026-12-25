import { ancestors, childrenIndex, locationIndex, type FleetSystem, type FleetView } from "./fleet";
import { countWord } from "./outline";
import { componentSlots } from "./child_slots";
import { entityLabel } from "./entities";
import type { HealthState } from "./health";
import type { SystemBody, ComponentCard } from "./system_zoom";

// The detail view's model (#872). Systems are the unit Omniglass monitors;
// locations are folders and metadata about where; components are the pieces of
// systems. So there is one detail view per system, its location shown as a card
// of context, and a location holding exactly one system lands on that system
// rather than showing a second, thinner view of the same room.
//
// Pure: where an address lands and what the path says are the facts an
// operator would dispute, so they are tested here without a DOM.

export type Landing = { kind: "system"; id: string } | { kind: "location" };

export type Crumb = { kind: "location" | "system"; id: string; label: string };

// The systems bound at a location, by label.
export function systemsAtLocation(view: FleetView, locationId: string): FleetSystem[] {
  return (view.systems ?? [])
    .filter((s) => s.location === locationId)
    .sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)) || a.id.localeCompare(b.id));
}

// Where a location's address lands: on its system when it holds exactly one,
// since that system is what the operator came to see; otherwise on the location.
export function landingFor(view: FleetView, locationId: string): Landing {
  const here = systemsAtLocation(view, locationId);
  return here.length === 1 ? { kind: "system", id: here[0].id } : { kind: "location" };
}

const locationCrumbs = (view: FleetView, locationId: string): Crumb[] =>
  ancestors(locationId, locationIndex(view)).map((l) => ({ kind: "location" as const, id: l.id, label: entityLabel(l) }));

// A component's location path for the header's second line: the chain down to
// where it sits (its primary system rides the first line instead).
export const locationPath = (view: FleetView, locationId: string | null | undefined): Crumb[] => (locationId ? locationCrumbs(view, locationId) : []);

// A system's path. A sole system's view carries its location as the address in its title, so the path
// ends at the location's parent; a location shared by several systems has a view of
// its own, so the path keeps it. An unplaced system has no path.
export function systemCrumbs(view: FleetView, systemId: string): Crumb[] {
  const s = (view.systems ?? []).find((x) => x.id === systemId);
  if (!s?.location) return [];
  const chain = locationCrumbs(view, s.location);
  return systemsAtLocation(view, s.location).length === 1 ? chain.slice(0, -1) : chain;
}

// A component's path: the locations down to where it sits. Where its primary
// system is the only one at that location, the location and the system are one
// crumb (the system, whose view is the room's), so the room is never named
// twice. A system elsewhere is not appended: it reads as its own location, and
// "Rack Room / Auditorium" would say the auditorium is inside the rack room.
// The systems a component serves are listed on its view.
export function componentCrumbs(view: FleetView, locationId: string | null | undefined, primarySystemId: string | null | undefined): Crumb[] {
  const chain = locationId ? locationCrumbs(view, locationId) : [];
  const s = primarySystemId ? (view.systems ?? []).find((x) => x.id === primarySystemId) : undefined;
  if (!s) return chain;
  const crumb: Crumb = { kind: "system", id: s.id, label: entityLabel(s) };
  if (s.location && s.location === locationId && systemsAtLocation(view, s.location).length === 1) return [...chain.slice(0, -1), crumb];
  if (!locationId) return [crumb];
  return chain;
}

// The slots a component staffs in one system, by label: read from the
// system's declared slots, since a membership says THAT a component belongs,
// and the slot says what it does there.
export function slotsOf(componentName: string, declared: { name: string; label?: string; holds?: string; assigned_to?: string[] | null }[]): string[] {
  return componentSlots(declared).filter((r) => (r.assigned_to ?? []).includes(componentName)).map((r) => entityLabel({ name: r.name, label: r.label }));
}

// A system's components as rows (#872), the outline's row idiom rather than a
// grid of cards. A member reads its slot in a column; a slot earns a group
// (a header with its arithmetic, its occupants beneath, its gap as empty
// slots) only where it says something a column cannot: a quorum beyond one,
// a shortfall, or nobody staffing it. A slot with the system's own alarm open
// on it reads what that alarm does to the system (#3645), which is not worked
// out here. A slot short of members draws as short, never as a health.

export type MemberRow = {
  // What the row opens: a child system in a slot is a system (#3645).
  kind: "component" | "system";
  id: string;
  name: string;
  label: string;
  slot: string;
  product: string;
  icon: string;
  health: HealthState | null;
  alarm?: string;
  also: string[];
  noSlot: boolean;
  // A service in a slot (#3756): it serves the system from outside. Its id is
  // empty when the reader may not open it.
  service?: boolean;
  // What the service says of this system's record, when it is not listing it:
  // dropped, or not reported yet.
  record?: "missing" | "never";
};
export type MemberGroup = {
  key: string;
  label: string;
  arithmetic: string;
  tone: "degraded" | "outage" | null;
  members: MemberRow[];
  // The seats nobody staffs.
  empty: number;
  // The occupants this reader may not open (#3033): held seats, counted and
  // never named, so neither an empty slot nor a member row.
  hidden: number;
};
export type MemberContext = {
  health: (id: string) => HealthState | null;
  alarm: (id: string) => string | undefined;
  product: (id: string) => string;
  label: (id: string, name: string) => string;
  icon: (id: string) => string;
  // A child system's label and recorded health.
  system?: (id: string, name: string) => { label: string; health: HealthState | null };
  // What the system's open alarm on a slot does to the system, if one is open.
  slotEffect?: (slot: string) => "degraded" | "outage" | undefined;
};

export function memberModel(body: SystemBody, ctx: MemberContext): { rows: MemberRow[]; groups: MemberGroup[] } {
  const recordOf = { missing: "missing", never_reported: "never", live: undefined, unknown: undefined } as const;
  const serviceRow = (c: ComponentCard, service: NonNullable<ComponentCard["service"]>, slot: string): MemberRow => ({
    kind: "component", id: c.componentId, name: c.name, label: service.label, slot, service: true, record: service.presence && recordOf[service.presence],
    product: ctx.product(c.componentId), icon: ctx.icon(c.componentId), health: service.health ?? null, alarm: ctx.alarm(c.componentId), also: [], noSlot: false,
  });
  const row = (c: ComponentCard, slot: string): MemberRow => (c.service ? serviceRow(c, c.service, slot) : c.systemId !== undefined ? childRow(c, c.systemId, slot) : {
    kind: "component",
    id: c.componentId,
    name: c.name,
    label: ctx.label(c.componentId, c.name),
    slot,
    product: ctx.product(c.componentId),
    icon: ctx.icon(c.componentId),
    health: ctx.health(c.componentId),
    alarm: ctx.alarm(c.componentId),
    also: c.shared,
    noSlot: c.noSlot && c.slots.length === 0,
  });
  const childRow = (c: ComponentCard, id: string, slot: string): MemberRow => ({
    kind: "system", id, name: c.name, slot, product: "", icon: "",
    ...(ctx.system?.(id, c.name) ?? { label: c.name, health: null }),
    alarm: ctx.alarm(id),
    also: [], noSlot: false,
  });
  const rows = body.cards.map((c) => row(c, c.slots.map((r) => (r.position ? `${r.label} (${r.position})` : r.label)).join(", ")));
  const groups = body.groups.map((g) => {
    const tone: MemberGroup["tone"] = ctx.slotEffect?.(g.name) ?? null;
    return {
      key: g.name,
      label: g.label,
      arithmetic: g.quorum === 0 ? "Optional" : `${g.satisfying} of ${g.quorum}${g.healthy < g.satisfying ? `, ${g.healthy} healthy` : ""}${g.spare > 0 ? `, ${g.spare} spare` : ""}`,
      tone,
      // Inside its group a member's slot is the group; the column names its
      // position, if any (what tells it from its siblings),
      // and the other slots it fills, since its one home is this group.
      members: g.memberCards.map((c) => row(c, [
        c.slots.find((r) => r.label === g.label)?.position ?? "",
        ...c.slots.filter((r) => r.label !== g.label).map((r) => (r.position ? `${r.label} (${r.position})` : r.label)),
      ].filter(Boolean).join(", "))),
      // Seats nobody staffs: a down occupant still holds its seat, and its
      // failure is the alarms' to explain, not a gap.
      empty: g.empty,
      hidden: g.hidden,
    };
  });
  return { rows, groups };
}

// glanceMembers is the members a system's At a glance lists (#3163): every
// member filling a slot, once, in the order the Components section lists them
// (its rows, then each slot group's). A component sitting in no slot is not
// the system's to headline, nor is a service that serves it from outside, and a
// hidden occupant is never a row at all.
export function glanceMembers(m: { rows: MemberRow[]; groups: MemberGroup[] }): MemberRow[] {
  const seen = new Set<string>();
  return [...m.rows.filter((r) => !r.noSlot), ...m.groups.flatMap((g) => g.members)].filter((r) => !r.service && !seen.has(r.id) && !!seen.add(r.id));
}

// What a location holds, in the outline's words: the locations directly beneath it
// counted by their type's catalog label ("2 buildings, 1 floor"), or Empty.
export function contentsOf(view: FleetView, locationId: string, types: { name: string; label?: string }[]): string {
  const counts = new Map<string, number>();
  for (const c of childrenIndex(view).get(locationId) ?? []) counts.set(c.location_type, (counts.get(c.location_type) ?? 0) + 1);
  const label = (t: string) => entityLabel(types.find((x) => x.name === t) ?? { name: t });
  const parts = [...counts.entries()].map(([t, n]) => countWord(label(t), n));
  return parts.length > 0 ? parts.join(", ") : "Empty";
}
