// The system zoom's view model (#636): the typed slots a system needs filled.
//
// Two reads each carry half the story and this module merges them by slot
// name. The HEALTH read has the figures and the grouping facts (satisfying,
// short, down, choice, alternate, active); the SLOTS read has the declaration
// (accepted types, pinned products, positions and their labels). Nothing here
// computes a figure: every number and every health on a card is the server's
// own, which is the console-computes-no-health rule the health module states.
//
// The occupant wire carries names, not ids (a slot's assigned_to is the
// component's name within this system), so the shared-with chip resolves an
// occupant to its dot BY NAME within this system's own dots. Two members of
// one system sharing a name across rooms would collide here; the wire has no
// id to offer, and the first dot wins, which is the honest limit until the
// assignment wire grows one.

import type { AlarmRoot } from "./consequence";
import type { EffectiveSlotBody, FleetHealthOutputBody, HealthSlotBody } from "../api/api.gen";
import type { FleetView } from "./fleet";
import { entityLabel } from "./entities";
import { slotWords, sortAlarms } from "./alarms";
import type { SeverityLevel } from "./severity";

export type FleetHealth = FleetHealthOutputBody;
export type HealthSlot = HealthSlotBody;
export type EffectiveSlot = EffectiveSlotBody;

export type SlotOccupant = {
  name: string;
  // The component's id, so the page can open its leaf: names repeat across
  // rooms (every huddle has a videobar-1), ids do not. Empty only when the
  // fleet projection carries no dot for the name, which the wire never does
  // for an assigned member; the page then renders the name without a link.
  componentId: string;
  // Down means the occupant's OWN health is outage: it holds the slot and
  // cannot serve it, the opposite of a slot nobody filled.
  down: boolean;
  // The labels of the OTHER systems this occupant also serves, empty for an
  // unshared component.
  sharedWith: string[];
  // The declared position label, where the slot labels its positions.
  positionLabel?: string;
  // The declared 1-based slot number this occupant holds, defaulting to its
  // assignment order when the slot declares none: the map join key (#791).
  position: number;
};

export type SlotVM = {
  name: string;
  label: string;
  quorum: number;
  satisfying: number;
  short: number;
  // Occupants beyond quorum: the redundancy an operator wants to see racked.
  spare: number;
  impact: string;
  impaired: boolean;
  active: boolean;
  choice?: string;
  alternate?: string;
  acceptedTypes: string[];
  pinnedProducts: string[];
  occupants: SlotOccupant[];
  // Occupants the reader may not open: counted by the health read, never
  // named (#3033). They hold seats, so they are neither an unstaffed gap nor
  // a position's label.
  hidden: number;
  // The kind of gap a short slot has: unstaffed (nobody assigned enough, a
  // commissioning gap, reads incomplete) or occupant-down (assigned hardware
  // failing, the slot's declared impact applies). none when whole.
  gap: "none" | "unstaffed" | "occupant-down";
};

export type AlternateVM = { name: string; active: boolean; slots: SlotVM[] };
export type ChoiceVM = { name: string; activeAlternate?: string; alternates: AlternateVM[] };

export type SystemZoomVM = {
  unconditional: SlotVM[];
  // choices carries only the ANSWERING build per choice. The alternate a
  // system did not choose is a configuration fact, not an operational one: a
  // room does not change build without an edit, so the losing build's slots
  // are the standard editor's to show, and rendering them here as outstanding
  // work was the noise the operator-clarity ruling removed. `activeAlternate`
  // names the build so the card can say which.
  choices: ChoiceVM[];
  // Members filling no slot: in the system and accounted for, which is a
  // legitimate state, never an error.
  noSlot: { componentId: string; name: string; sharedWith: string[] }[];
};

export function systemZoomVM(health: FleetHealth, declared: EffectiveSlot[], view: FleetView, systemId: string): SystemZoomVM {
  const declaredByName = new Map(declared.map((r) => [r.name, r]));
  const self = (view.systems ?? []).find((s) => s.id === systemId);
  const dotsByName = new Map((self?.dots ?? []).map((d) => [d.name, d]));

  // Component id -> the labels of the other systems whose dots carry it.
  const sharedWith = (componentId: string): string[] =>
    (view.systems ?? [])
      .filter((s) => s.id !== systemId && (s.dots ?? []).some((d) => d.component === componentId))
      .map((s) => entityLabel(s));

  const toSlot = (r: HealthSlot): SlotVM => {
    const decl = declaredByName.get(r.name);
    const positions = decl?.positions ?? [];
    const labels = decl?.position_labels ?? [];
    // The slots read lists occupants by name with their positions beside them,
    // and the health read lists its own (each is the reader's view): a
    // position belongs to the name it was declared against, never to the
    // index of either list (#3033). A name held twice takes its positions in
    // order.
    const positionsByName = new Map<string, number[]>();
    (decl?.assigned_to ?? []).forEach((name, i) => {
      if (positions[i] !== undefined) positionsByName.set(name, [...(positionsByName.get(name) ?? []), positions[i]]);
    });
    const occupants: SlotOccupant[] = (r.assigned_to ?? []).map((name, i) => {
      const dot = dotsByName.get(name);
      const pos = positionsByName.get(name)?.shift();
      const positionLabel = pos !== undefined && labels[pos - 1] ? labels[pos - 1] : undefined;
      const position = pos ?? i + 1;
      return {
        name,
        componentId: dot?.component ?? "",
        position,
        down: (r.down ?? []).includes(name),
        sharedWith: dot ? sharedWith(dot.component) : [],
        positionLabel,
      };
    });
    const down = (r.down ?? []).length > 0;
    const hidden = r.hidden ?? 0;
    // Every assignee holds a seat, named or not: a slot with as many as its
    // quorum wants is impaired because an occupant is failing, not because
    // nobody was assigned.
    const held = occupants.length + hidden;
    return {
      name: r.name,
      label: entityLabel(r),
      quorum: r.quorum,
      satisfying: r.satisfying,
      short: r.short,
      spare: r.spare ?? 0,
      impact: r.impact,
      impaired: r.impaired,
      active: r.active,
      choice: r.choice,
      alternate: r.alternate,
      acceptedTypes: decl?.accepted_types ?? [],
      pinnedProducts: decl?.pinned_products ?? [],
      occupants,
      hidden,
      gap: !r.impaired ? "none" : down || (hidden > 0 && held >= r.quorum) ? "occupant-down" : "unstaffed",
    };
  };

  const slots = (health.slots ?? []).map(toSlot);
  const unconditional = slots.filter((s) => !s.choice);

  const choices: ChoiceVM[] = [];
  for (const slot of slots) {
    if (!slot.choice || !slot.alternate) continue;
    // Only the build in use reaches the zoom (see SystemZoomVM.choices).
    if (!slot.active) continue;
    let choice = choices.find((c) => c.name === slot.choice);
    if (!choice) {
      choice = { name: slot.choice, activeAlternate: undefined, alternates: [] };
      choices.push(choice);
    }
    let alt = choice.alternates.find((a) => a.name === slot.alternate);
    if (!alt) {
      alt = { name: slot.alternate, active: slot.active, slots: [] };
      choice.alternates.push(alt);
    }
    alt.slots.push(slot);
    if (slot.active) choice.activeAlternate = slot.alternate;
  }
  // The answering build leads; the builds this room did not choose follow.
  for (const c of choices) c.alternates.sort((a, b) => Number(b.active) - Number(a.active) || a.name.localeCompare(b.name));

  // Members filling no slot: the system's dots minus every occupant name.
  const occupied = new Set(slots.flatMap((s) => s.occupants.map((o) => o.name)));
  const noSlot = (self?.dots ?? [])
    .filter((d) => !occupied.has(d.name))
    .map((d) => ({ componentId: d.component, name: d.name, sharedWith: sharedWith(d.component) }));

  return { unconditional, choices, noSlot };
}

// One active alarm on the system, joined for the strip (#785): the health
// read already carries every alarm on a down occupant per slot; this flattens
// the ACTIVE slots' alarms (an inactive alternate's alarms did not move the
// health, and rendering one would contradict the header), joins the slot's
// label and the component's uuid (the wire's component_id; names repeat
// across rooms), and orders worst first.
export type AlarmRow = {
  id: string;
  severity: string;
  message: string;
  // What the alarm is about within its component (the endpoint a
  // reachability alarm names), "" when it has none: two alarms of one rule on
  // one component differ only here.
  instance: string;
  component: string;
  componentId: string | null;
  slotLabel: string;
  // Where the alarmed member sits (#2459): "impairs <slot>" when its alarm is
  // why the slot is impaired, "in <slot>" when it sits in a slot its alarm
  // does not impair, "not in a slot" when it fills none (shown, and moving
  // nothing above the component, ADR-2459).
  where: string;
  outsideSlot: boolean;
  raisedAt: string;
  // The acknowledgement the health read carries (#990), orthogonal to cleared.
  acknowledged: boolean;
  acknowledgedAt: string | null;
  acknowledgedBy: string;
  // The snooze the health read carries (#2448): Snooze is offered only while
  // there is none, Unsnooze and the chip while there is.
  snoozedUntil: string | null;
  snoozedBy: string;
  // Dependency correlation (#3102): whether an upstream's outage explains
  // it, and the root as far as the reader may open it (null otherwise).
  consequential: boolean;
  root: AlarmRoot | null;
  // Who owns it (#3200): a member, or the system itself for a standard
  // rule's evaluation over its slots together (componentId is then null).
  owner: "component" | "system";
  // The raising rule by name ("" for a hand-raised alarm), and for a system's
  // alarm the slots it is about, each with the member evaluated there.
  rule: string;
  slots: string;
  // The slots by name alone, what the strip shows; slots carries the members
  // too, for its tooltip.
  slotNames: string;
  // Drawn under its root: a consequence whose root is on the strip.
  nested: boolean;
};

export function alarmRows(health: FleetHealth, levels?: SeverityLevel[] | null): AlarmRow[] {
  // The alarm wire names its component twice (healthAlarmBody): by name, the
  // text an operator recognises, and by uuid (component_id), the identity the
  // link opens. Names repeat across rooms, so nothing matches on the name.
  const rows: AlarmRow[] = [];
  for (const r of health.slots ?? []) {
    if (!r.active) continue;
    for (const a of r.alarms ?? []) {
      rows.push({
        id: a.id,
        severity: a.severity,
        message: a.message,
        instance: a.instance ?? "",
        component: a.component,
        componentId: a.component_id || null,
        slotLabel: entityLabel(r),
        where: `impairs ${entityLabel(r)}`,
        outsideSlot: false,
        raisedAt: a.raised_at,
        acknowledged: a.acknowledged ?? false,
        acknowledgedAt: a.acknowledged_at ?? null,
        acknowledgedBy: a.acknowledged_by ?? "",
        snoozedUntil: a.snoozed_until ?? null,
        snoozedBy: a.snoozed_by ?? "",
        consequential: a.consequential ?? false,
        root: a.root_alarm ?? null,
        owner: "component",
        rule: "",
        slots: "",
        slotNames: "",
        nested: false,
      });
    }
  }
  // Every member's open alarms (#2459), slotted or not, after the slots'
  // own: a slot's row says it impairs, so it wins the dedupe below. A member
  // that sits only in a build not in use stays out, for the reason above.
  const activeSlots = (health.slots ?? []).filter((r) => r.active);
  for (const m of health.members ?? []) {
    // By the slot's name the member carries, never the member's own name:
    // names repeat across placements (#627).
    const slot = m.slot ? activeSlots.find((r) => r.name === m.slot) : undefined;
    if (!m.outside_slot && !slot) continue;
    for (const a of m.alarms ?? []) {
      rows.push({
        id: a.id,
        severity: a.severity,
        message: a.message,
        instance: a.instance ?? "",
        component: a.component,
        componentId: a.component_id || m.id || null,
        slotLabel: slot ? entityLabel(slot) : "",
        where: slot ? `in ${entityLabel(slot)}` : "not in a slot",
        outsideSlot: m.outside_slot,
        raisedAt: a.raised_at,
        acknowledged: a.acknowledged ?? false,
        acknowledgedAt: a.acknowledged_at ?? null,
        acknowledgedBy: a.acknowledged_by ?? "",
        snoozedUntil: a.snoozed_until ?? null,
        snoozedBy: a.snoozed_by ?? "",
        consequential: a.consequential ?? false,
        root: a.root_alarm ?? null,
        owner: "component",
        rule: "",
        slots: "",
        slotNames: "",
        nested: false,
      });
    }
  }
  // The system's own open alarms (#3200), a standard rule's evaluation over its
  // slots together: on the system, about the slots it names.
  for (const a of health.alarms ?? []) {
    rows.push({
      id: a.id,
      severity: a.severity,
      message: a.message,
      instance: a.instance ?? "",
      component: "",
      componentId: null,
      slotLabel: "",
      where: "on the system",
      outsideSlot: false,
      raisedAt: a.raised_at,
      acknowledged: a.acknowledged ?? false,
      acknowledgedAt: a.acknowledged_at ?? null,
      acknowledgedBy: a.acknowledged_by ?? "",
      snoozedUntil: a.snoozed_until ?? null,
      snoozedBy: a.snoozed_by ?? "",
      consequential: a.consequential ?? false,
      root: a.root_alarm ?? null,
      owner: "system",
      rule: a.raised_by_rule ?? "",
      slots: slotWords(a.slots),
      slotNames: (a.slots ?? []).map((x) => x.slot).join(", "),
      nested: false,
    });
  }
  // The wire repeats an alarm under every slot its down component staffs;
  // the strip is a list of alarms, not of slot pairings, so the first
  // occurrence after the worst-first sort wins.
  const sorted = sortAlarms(rows.map((r) => ({ ...r, raised_at: r.raisedAt })), levels).map(({ raised_at: _, ...r }) => r as AlarmRow);
  const seen = new Set<string>();
  return nestUnderRoots(sorted.filter((r) => (seen.has(r.id) ? false : (seen.add(r.id), true))));
}

// nestUnderRoots draws a consequence directly under its root when the root
// is on the strip (#3102, #3209), marked nested; one whose root is not keeps
// its place in the worst-first order. Roots keep that order too.
export function nestUnderRoots(rows: AlarmRow[]): AlarmRow[] {
  const here = new Set(rows.map((r) => r.id));
  const under = new Map<string, AlarmRow[]>();
  for (const r of rows) {
    const rid = r.consequential ? r.root?.id : undefined;
    if (rid && rid !== r.id && here.has(rid)) under.set(rid, [...(under.get(rid) ?? []), { ...r, nested: true }]);
  }
  const placed = new Set([...under.values()].flat().map((r) => r.id));
  const out: AlarmRow[] = [];
  for (const r of rows) {
    if (placed.has(r.id)) continue;
    out.push(r, ...(under.get(r.id) ?? []));
  }
  return out;
}

// The header's since-when (#785): the last recorded transition and its age. Null
// when nothing was ever recorded, and the header then says nothing rather
// than inventing a duration.
// A change of cause at one health is a transition too (#3102): the since-when is
// the first transition of the current run of the same health, not the last transition.
export function sinceOf(health: FleetHealth, now: number): { ts: string; ms: number } | null {
  const t = health.transitions ?? [];
  if (t.length === 0) return null;
  let i = t.length - 1;
  while (i > 0 && t[i - 1].health === t[i].health) i--;
  const start = t[i];
  return { ts: start.ts, ms: now - Date.parse(start.ts) };
}

// The components-first body (#790): the operator's question is "what is in
// this room and is it fine", so the unit of the page is the COMPONENT, its
// slot a badge on the card. Slot-level structure appears only where it says
// something a badge cannot: a slot that wants more than one occupant, a slot
// that is short, or a slot nobody staffed. In the 99% case (one slot, one
// healthy occupant) the room is a flat row of cards.
export type CardSlot = { label: string; position?: string };
export type ComponentCard = {
  componentId: string;
  name: string;
  down: boolean;
  shared: string[];
  slots: CardSlot[];
  noSlot: boolean;
};
export type SlotGroup = {
  name: string;
  label: string;
  quorum: number;
  satisfying: number;
  short: number;
  spare: number;
  impact: string;
  // The occupant names, in position order; empty for an unstaffed slot.
  members: string[];
  // Occupants the reader may not open: counted, never named (#3033).
  hidden: number;
  // The occupants' full cards, badges included: a grouped component has ONE
  // home on the page (inside its group), so a bar that also answers an
  // ungrouped slot renders here wearing both badges.
  memberCards: ComponentCard[];
};
export type SystemBody = { cards: ComponentCard[]; groups: SlotGroup[] };

export function componentCards(vm: SystemZoomVM): SystemBody {
  // Active slots only: the build not in use stays in the standard editor.
  const activeSlots: SlotVM[] = [
    ...vm.unconditional.filter((s) => s.active),
    ...vm.choices.flatMap((c) => c.alternates.filter((a) => a.active).flatMap((a) => a.slots.filter((r) => r.active))),
  ];

  const groups: SlotGroup[] = [];
  const byComponent = new Map<string, ComponentCard>();
  const card = (o: { componentId: string; name: string; down?: boolean; sharedWith?: string[] }): ComponentCard => {
    let c = byComponent.get(o.name);
    if (!c) {
      c = { componentId: o.componentId, name: o.name, down: o.down ?? false, shared: o.sharedWith ?? [], slots: [], noSlot: false };
      byComponent.set(o.name, c);
    }
    return c;
  };

  for (const slot of activeSlots) {
    // Grouping earns its chrome: quorum beyond one, or anything short of
    // whole (an unstaffed or short slot is outstanding work the badge
    // cannot carry).
    const grouped = slot.quorum > 1 || slot.short > 0 || slot.occupants.length + slot.hidden === 0 || slot.hidden > 0;
    if (grouped) {
      groups.push({
        name: slot.name,
        label: slot.label,
        quorum: slot.quorum,
        satisfying: slot.satisfying,
        short: slot.short,
        spare: slot.spare,
        impact: slot.impact,
        members: slot.occupants.map((o) => o.name),
        hidden: slot.hidden,
        memberCards: [],
      });
    }
    for (const o of slot.occupants) {
      const c = card(o);
      c.down = c.down || o.down;
      c.shared = [...new Set([...c.shared, ...o.sharedWith])];
      c.slots.push({ label: slot.label, position: o.positionLabel });
    }
  }
  for (const m of vm.noSlot) {
    const c = card(m);
    c.noSlot = true;
  }
  // A grouped slot's occupants render inside the group, full card and all
  // badges; the flat row holds only components whose every slot is ungrouped
  // (plus the no-slot members).
  const groupedNames = new Set(groups.flatMap((g) => g.members));
  for (const g of groups) g.memberCards = g.members.map((n) => byComponent.get(n)!).filter(Boolean);
  const cards = [...byComponent.values()].filter((c) => !groupedNames.has(c.name));
  return { cards, groups };
}
