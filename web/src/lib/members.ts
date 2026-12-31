import { api, NoAnswerError } from "../api/client";
import type { SystemMemberBody } from "../api/api.gen";
import { entityLabel } from "./entities";
import type { TreeNode } from "./treeselect";
import { assignSlot, unassignSlot } from "./system_slots";
import { query } from "@solidjs/router";
import { liveRead } from "./live";
import { keyPrefix } from "./read";
import { justSend, type Step } from "./leave_guard";

// The membership data layer: thin typed wrappers over the generated client.
//
// MEMBERSHIP is a component's binding to a system, and a SLOT is what that
// membership does. They are one attachment at two levels rather than two facts
// that can drift apart, which is why staffing a slot creates the membership.
//
// It is MANY-VALUED: a shared component belongs to every system it serves, so a
// divisible room's shared bar is a member of both halves. The console reads it
// from the component's end; membership itself is written by staffing a slot.
//
// PRIMARY is the membership that answers a question asked with no system in hand.
// It is a default for context-free callers, not a resolution rule: anything naming
// a system resolves against that system. A component's first membership takes it
// automatically, so a component in exactly one system never meets the concept.

export type Member = SystemMemberBody;

// componentSystems reads the systems this component belongs to. A shared device
// answers with more than one, which is the whole reason the relation exists.
export async function componentSystems(name: string): Promise<Member[]> {
  const { data, error } = await api.GET("/components/{name}/memberships", {
    params: { path: { name } },
  });
  if (error) throw error;
  return (data?.memberships ?? []) as Member[];
}

export const componentSystemsQuery = query(componentSystems, "component-systems");

// The system's end of the same relation (#940): every member of one system,
// each carrying its own recorded health. A system's view polls its members'
// health here, one request for the system, never the whole fleet view.
export async function systemMembers(name: string): Promise<Member[]> {
  const { data, error } = await api.GET("/systems/{name}/members", {
    params: { path: { name } },
  });
  if (error) throw error;
  return (data?.members ?? []) as Member[];
}

export const systemMembersQuery = query(systemMembers, "system-members");
// The system page's read: fresh over the tab's stream on the system's topic.
// systemMembersKeys is every read of one system's members, for revalidate.
export const systemMembersKeys = (name: string): string[] => [keyPrefix(systemMembersQuery, name), keyPrefix(systemMembersLive, name)];
export const systemMembersLive = liveRead("system-members/live", (name: string) => systemMembers(name), (name) => [`system:${name}`]);

// The writes (#767). Membership is its own verb, not a field on the component's
// PATCH or move: the three routes below are the whole write surface, and each
// needs system:update on the system AND component:update on the component.
// Callers surface the server's refusal verbatim (a 403 names which end failed,
// a 404 is the non-disclosing out-of-scope answer, a 409 is a slot still held).

// addSystemMember puts the component in the system. Idempotent; the component's
// first membership becomes its primary on its own.
export async function addSystemMember(system: string, component: string): Promise<void> {
  const { error } = await api.PUT("/systems/{name}/members/{component}", {
    params: { path: { name: system, component } },
  });
  if (error) throw error;
}

// removeSystemMember takes the component out of the system. Refused with a 409
// while it still fills a slot there.
export async function removeSystemMember(system: string, component: string): Promise<void> {
  const { error } = await api.DELETE("/systems/{name}/members/{component}", {
    params: { path: { name: system, component } },
  });
  if (error) throw error;
}

// setPrimaryMember makes this membership the component's default system. A
// component that is not a member there is a 404, so the caller adds first.
export async function setPrimaryMember(system: string, component: string): Promise<void> {
  const { error } = await api.POST("/systems/{name}/members/{component}:setPrimary", {
    params: { path: { name: system, component } },
  });
  if (error) throw error;
}

// One step of a membership change, in the order it must run.
export type MembershipStep =
  | { op: "add" | "setPrimary" | "remove"; system: string }
  | { op: "assign" | "unassign"; system: string; slot: string };

// planMembershipChanges turns what the operator asked for into the calls that
// make it so, as data, so the ordering rules are testable without a network.
//
// `wantPrimary` is the primary the operator chose: undefined means they never
// touched it, "" means they cleared it, anything else is a system id. `removed`
// are the other memberships they took out. The primary moves first (add if not
// yet a member, then setPrimary, since setPrimary on a non-member is a 404) and
// removals run last, so a refusal partway leaves the component in a system
// rather than in none. A system being promoted is never removed, even if its
// chip was staged for removal first.
//
// `added` are the "Also serves..." systems: memberships the operator staged
// without touching the primary. They are adds only (a system also being
// promoted is added once, ahead of its setPrimary).
export function planMembershipChanges(current: Member[], wantPrimary: string | undefined, removed: ReadonlySet<string>, added: ReadonlySet<string> = new Set()): MembershipStep[] {
  const steps: MembershipStep[] = [];
  const currentPrimary = current.find((m) => m.primary)?.system_id ?? "";
  const isMember = (id: string) => current.some((m) => m.system_id === id);
  let promoted = "";
  for (const id of added) {
    if (!isMember(id)) steps.push({ op: "add", system: id });
  }
  const gone = new Set<string>();
  if (wantPrimary !== undefined && wantPrimary !== currentPrimary) {
    if (wantPrimary === "") {
      if (currentPrimary) { steps.push({ op: "remove", system: currentPrimary }); gone.add(currentPrimary); }
    } else {
      promoted = wantPrimary;
      if (!isMember(wantPrimary) && !added.has(wantPrimary)) steps.push({ op: "add", system: wantPrimary });
      steps.push({ op: "setPrimary", system: wantPrimary });
    }
  }
  for (const id of removed) {
    if (id === promoted || gone.has(id) || !isMember(id)) continue;
    steps.push({ op: "remove", system: id });
  }
  return steps;
}

// MemberDraft is what a person has changed about a component's systems on its
// form and not saved: the primary chosen (undefined is untouched), the systems
// taken out and the ones added. `lifted` remembers a chosen primary whose system
// was then taken out, so putting the system back gives it the role again.
export type MemberDraft = { primary: string | undefined; removed: ReadonlySet<string>; added: ReadonlySet<string>; lifted?: string };

export const noMemberDraft = (): MemberDraft => ({ primary: undefined, removed: new Set(), added: new Set() });

// One click on the field: X on a stored chip (remove) or a new one (unadd),
// Also serves (add), or Primary system (primary).
export type MemberClick = { click: "remove" | "unadd" | "add" | "primary"; system: string };

const without = (set: ReadonlySet<string>, id: string) => new Set([...set].filter((x) => x !== id));

export function draftMember(d: MemberDraft, { click, system }: MemberClick, stored: ReadonlySet<string>): MemberDraft {
  const chosen = d.primary === system;
  if (click === "primary") return { ...d, primary: system, removed: without(d.removed, system), lifted: undefined };
  if (click === "unadd") {
    return { ...d, added: without(d.added, system), primary: chosen ? undefined : d.primary, lifted: chosen ? system : d.lifted };
  }
  if (click === "remove") {
    return { ...d, removed: new Set(d.removed).add(system), added: without(d.added, system), primary: chosen ? undefined : d.primary, lifted: chosen ? system : d.lifted };
  }
  // Putting back a system that waits to be removed takes the removal back, and
  // is not an add: there is nothing to send.
  const takeBack = d.removed.has(system) && stored.has(system);
  return {
    ...d,
    removed: without(d.removed, system),
    added: takeBack ? d.added : new Set(d.added).add(system),
    primary: d.primary === undefined && d.lifted === system ? system : d.primary,
  };
}

// memberOutcome is what Save will leave: the chips the field draws and the calls
// Save makes come from here, so the two cannot disagree (#4397). The calls are
// played over the memberships with the server's rules for the primary: a
// component's first membership takes it, and a removal that leaves exactly one
// hands it to that one. A chosen primary whose system the component is neither
// in nor being added to is gone: it is not sent, and `gone` names it.
export function memberOutcome(current: Member[], d: MemberDraft) {
  // A system the reader may not open has no id; it still counts.
  const key = (m: Member) => m.system_id ?? `closed:${m.system}`;
  const stored = current.map(key);
  const chosen = d.primary;
  const gone: Dropped[] = chosen && !stored.includes(chosen) && !d.added.has(chosen) ? [{ change: "primary", system: chosen }] : [];
  const draft: MemberDraft = gone.length ? { ...d, primary: undefined } : d;
  let held = [...stored];
  let primary: string | undefined = current.filter((m) => m.primary).map(key)[0];
  for (const s of planMembershipChanges(current, draft.primary, draft.removed, draft.added)) {
    if (s.op === "add") {
      if (!held.length) primary = s.system;
      if (!held.includes(s.system)) held.push(s.system);
    } else if (s.op === "setPrimary") primary = s.system;
    else if (s.op === "remove") {
      held = held.filter((h) => h !== s.system);
      if (primary === s.system) primary = undefined;
      if (primary === undefined && held.length === 1) primary = held[0];
    }
  }
  const ids = new Set(current.flatMap((m) => m.system_id ?? []));
  const chips = held.filter((h) => !h.startsWith("closed:")).map((id) => ({ id, staged: !ids.has(id) }));
  return { draft, chips, primary: primary ?? "", gone };
}

// A change that could not be kept.
export type Dropped = { change: "primary" | "removal"; system: string };

// stillDropped keeps the dropped changes the form still differs from: a primary
// while another system (or none) is shown as primary, a removal while the system
// still shows. A line that stops differing is forgotten by the caller, for good.
export function stillDropped(dropped: Dropped[], shown: { chips: { id: string }[]; primary: string }): Dropped[] {
  return dropped.filter((d) => (d.change === "primary" ? shown.primary !== d.system : shown.chips.some((c) => c.id === d.system)));
}

// draftAfterMove is what is left of the draft once a move has put the component
// into `to`, made it primary, and left the systems in `left`; `from` was the
// primary before it. A change the move did is done. A removal of the system
// moved into, and another choice of primary, contradict the move: they are
// dropped and named. Everything else still waits for Save.
export function draftAfterMove(d: MemberDraft, moved: { to: string; from: string; left: string[] }): { draft: MemberDraft; dropped: Dropped[] } {
  const dropped: Dropped[] = [];
  if (d.removed.has(moved.to)) dropped.push({ change: "removal", system: moved.to });
  if (d.primary !== undefined && d.primary !== moved.to && d.primary !== moved.from) dropped.push({ change: "primary", system: d.primary });
  const removed = new Set([...d.removed].filter((id) => id !== moved.to && !moved.left.includes(id)));
  return { draft: { primary: undefined, removed, added: without(d.added, moved.to) }, dropped };
}

// planSystemMove: "Move to..." another system, as data. A move is the whole
// relocation of the component's primary membership: join the destination
// (staffing a slot there when one was chosen, which creates the membership),
// make it primary, then leave the system it was in, freeing the slots it held
// there first since a held slot refuses the leave. Memberships other than the
// primary are not touched: a shared component that serves two rooms and is moved
// out of one keeps the other. `fromSlots` are the slots the component fills in
// the system it leaves, read by the caller from that system.
// `from` names the system being left when a refused move is tried again: by then
// the destination may already be the primary. `also` are further systems to
// leave: ones a half-done move joined and that are not wanted after all.
export function planSystemMove(a: { members: Member[]; to: string; from?: string; toSlot?: string; fromSlots: string[]; also?: { system: string; slots: string[] }[] }): MembershipStep[] {
  const from = a.from ?? a.members.find((m) => m.primary)?.system_id ?? "";
  const steps: MembershipStep[] = [];
  if (a.toSlot) steps.push({ op: "assign", system: a.to, slot: a.toSlot });
  else if (!a.members.some((m) => m.system_id === a.to)) steps.push({ op: "add", system: a.to });
  steps.push({ op: "setPrimary", system: a.to });
  for (const left of [{ system: from, slots: a.fromSlots }, ...(a.also ?? [])]) {
    if (!left.system || left.system === a.to || !a.members.some((m) => m.system_id === left.system)) continue;
    for (const slot of left.slots) steps.push({ op: "unassign", system: left.system, slot });
    steps.push({ op: "remove", system: left.system });
  }
  return steps;
}

// applyMembershipSteps runs a plan in order against one component, stopping at
// the first refusal (the thrown error is the server's problem body).
// A refusal names the system it is about (#4485), through nameOf.
export async function applyMembershipSteps(component: string, steps: MembershipStep[], sent: Step = justSend, nameOf: (system: string) => string = (s) => s): Promise<void> {
  for (const s of steps) {
    try {
      if (s.op === "assign") await sent(assignSlot(s.system, s.slot, component));
      else if (s.op === "unassign") await sent(unassignSlot(s.system, s.slot, component));
      else if (s.op === "add") await sent(addSystemMember(s.system, component));
      else if (s.op === "setPrimary") await sent(setPrimaryMember(s.system, component));
      else await sent(removeSystemMember(s.system, component));
    } catch (e) {
      const detail = (e as { detail?: unknown } | null)?.detail;
      // A lost answer is not a refusal, and keeps its own words.
      if (e instanceof NoAnswerError || typeof detail !== "string") throw e;
      throw { ...(e as object), detail: `${nameOf(s.system)}: ${detail}` };
    }
  }
}

// After a write, both ends of the relation and every cached copy of it are
// stale: the component's own memberships, and each system's member list
// (SystemZoom polls it), under whatever address (name or uuid) the caller keyed
// it by. The prefixes cover all of them. The component's row (primary_system) is
// the form's own componentsQuery revalidation.
export const MEMBERSHIP_KEYS = ["component-systems", "system-members"] as const;

// bindableSystemNodes: the systems a component may be put into, as picker
// nodes. Those the caller's system:update SCOPE actually reaches (#707), read
// off each row's server-computed `actions`, so a form never offers a choice the
// platform refuses on submit. Shared by the create form and the edit face so
// the two cannot disagree about what is offered. A parent outside the set is
// dropped, so the tree never points at a node it does not hold.
export function bindableSystemNodes(systems: { id: string; name: string; label?: string; parent_id?: string | null; actions?: string[] }[]): TreeNode[] {
  const rows = systems.filter((sy) => sy.actions?.includes("update"));
  const present = new Set(rows.map((sy) => sy.id));
  return rows.map((sy) => ({ id: sy.id, value: sy.id, label: entityLabel(sy), parentId: sy.parent_id && present.has(sy.parent_id) ? sy.parent_id : undefined }));
}
