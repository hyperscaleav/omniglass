import { api } from "../api/client";
import type { CreateSystemInputBody, SystemBody } from "../api/api.gen";

// Creating a system from a standard (#3289, #3291, ADR-3287): the system,
// built to a standard the fleet holds, and a component of the product the
// operator chose for each slot, assigned, in one write (POST /systems given
// slots). A slot left without a product lands empty. Everything below the
// fetch is pure, so the form's rules are unit-tested without a server.

export type SystemFromStandardBody = CreateSystemInputBody;
export type SystemFromStandardResult = SystemBody;

export async function createSystemFromStandard(body: SystemFromStandardBody): Promise<SystemFromStandardResult> {
  const { data, error } = await api.POST("/systems", { body });
  if (error) throw error;
  return data as SystemFromStandardResult;
}

// The driver input an address rides on (template.AddressInput in Go).
const ADDRESS_INPUT = "host";

type SlotLike = { name: string; label?: string; quorum: number; capacity?: number; pinned_products?: string[] | null; alternate?: string };

// What a slot offers the operator (ruled 2026-12-05): its pinned products when
// it pins any, else every product of a type it accepts (or a subtype of one),
// else every product. A slot pinning exactly one product comes pre-selected.
type ProductLike = { name: string; label?: string; component_type: string; kind?: string };
type TypeLike = { name: string; parent?: string };

function within(type: string, accepted: string, types: TypeLike[]): boolean {
  const parent = new Map(types.map((t) => [t.name, t.parent]));
  for (let cur: string | undefined = type, hops = 0; cur && hops < 64; cur = parent.get(cur), hops++) {
    if (cur === accepted) return true;
  }
  return false;
}

// takesProducts is whether a slot takes a component made with the system. A
// service, such as a meeting platform, is one component for the whole fleet: it
// fills a slot when one of its records is linked to the system (#3756), so a slot
// only a service fits is left out of the walk, and lands empty.
export function takesProducts(slot: SlotLike & { accepted_types?: string[] | null }, products: ProductLike[], types: TypeLike[]): boolean {
  const pins = slot.pinned_products ?? [];
  if (pins.length) return pins.some((n) => products.find((p) => p.name === n)?.kind !== "service");
  const accepted = slot.accepted_types ?? [];
  if (!accepted.length) return true;
  const fit = products.filter((p) => accepted.some((a) => within(p.component_type, a, types)));
  return fit.length === 0 || fit.some((p) => p.kind !== "service");
}

export function slotProducts<P extends ProductLike>(slot: SlotLike & { accepted_types?: string[] | null }, products: P[], types: TypeLike[]): (P | { name: string; label?: string })[] {
  const pins = slot.pinned_products ?? [];
  // A pin is offered by name even before (or without) the product list, so a
  // pre-selected pin always has its option.
  const made = products.filter((p) => p.kind !== "service");
  if (pins.length) return pins.filter((n) => products.find((p) => p.name === n)?.kind !== "service").map((n) => made.find((p) => p.name === n) ?? { name: n });
  const accepted = slot.accepted_types ?? [];
  if (!accepted.length) return made;
  return made.filter((p) => accepted.some((a) => within(p.component_type, a, types)));
}

// preselect is the walk's starting choice, the console's alone (the server
// chooses nothing, ADR-3287): each slot pinning exactly one product takes it,
// every unconditional slot and, of each choice, the slots of one alternate
// only, so the walk never starts out answering a choice two ways: the first by
// name whose slots all pin one product, else the one with the most single pins
// (the first by name on a tie).
export function preselect(slots: SlotLike[]): Record<string, string> {
  const sizes = new Map<string, Map<string, number>>();
  const pins = new Map<string, Map<string, number>>();
  const single = (r: SlotLike) => (r.pinned_products ?? []).length === 1;
  for (const r of slots) {
    if (!r.alternate) continue;
    const [choice, alt] = r.alternate.split("/");
    if (!sizes.has(choice)) { sizes.set(choice, new Map()); pins.set(choice, new Map()); }
    sizes.get(choice)!.set(alt, (sizes.get(choice)!.get(alt) ?? 0) + 1);
    if (single(r)) pins.get(choice)!.set(alt, (pins.get(choice)!.get(alt) ?? 0) + 1);
  }
  const taken = new Map<string, string>();
  for (const [choice, alts] of sizes) {
    const names = [...alts.keys()].sort();
    const p = (n: string) => pins.get(choice)!.get(n) ?? 0;
    let best = names.find((n) => p(n) > 0 && p(n) === alts.get(n)) ?? "";
    if (!best) {
      let most = 0;
      for (const n of names) if (p(n) > most) { best = n; most = p(n); }
    }
    if (best) taken.set(choice, best);
  }
  const out: Record<string, string> = {};
  for (const r of slots) {
    if (!single(r)) continue;
    if (r.alternate) {
      const [choice, alt] = r.alternate.split("/");
      if (taken.get(choice) !== alt) continue;
    }
    out[r.name] = r.pinned_products![0];
  }
  return out;
}

// pick sets one slot's product. A product chosen in one alternate of a choice
// answers it: the slots of its other alternates clear, and each empty slot of
// the chosen alternate that pins exactly one product takes it, as the walk's
// pre-selection fills an alternate.
export function pick(slots: SlotLike[], current: Record<string, string>, slot: string, product: string): Record<string, string> {
  const next = { ...current, [slot]: product };
  const alt = slots.find((r) => r.name === slot)?.alternate;
  if (!product || !alt) return next;
  const [choice] = alt.split("/");
  for (const r of slots) {
    if (!r.alternate || r.alternate.split("/")[0] !== choice || r.name === slot) continue;
    if (r.alternate !== alt) next[r.name] = "";
    else if (!next[r.name] && (r.pinned_products ?? []).length === 1) next[r.name] = r.pinned_products![0];
  }
  return next;
}

// How many components a slot given a product gets: its quorum, at least one,
// capped by its capacity.
export function slotCount(slot: SlotLike): number {
  const n = Math.max(1, slot.quorum);
  return slot.capacity != null && slot.capacity < n ? slot.capacity : n;
}

export type StandardSystemDraft = {
  standard: string;
  systemType: string;
  location: string;
  name: string;
  label: string;
  outpost: string;
  // The product chosen per slot; an empty one leaves the slot empty.
  products: Record<string, string>;
  // Per slot, one address per component in order; an empty one leaves that
  // component unattached.
  addresses: Record<string, string[]>;
};

const opt = (s: string | undefined): string | undefined => (s && s.trim() ? s.trim() : undefined);

export function systemFromStandardBody(d: StandardSystemDraft): SystemFromStandardBody {
  const slots: NonNullable<SystemFromStandardBody["slots"]> = {};
  for (const [slot, product] of Object.entries(d.products)) {
    if (!opt(product)) continue;
    // Keep the slot's components in order up to the last address given, so
    // the second can attach while the first does not.
    const list = d.addresses[slot] ?? [];
    let last = -1;
    list.forEach((a, i) => { if (opt(a)) last = i; });
    const attach = list.slice(0, last + 1).map((a): Record<string, string> => (opt(a) ? { [ADDRESS_INPUT]: a.trim() } : {}));
    slots[slot] = attach.length ? { product, attach } : { product };
  }
  return {
    standard_id: d.standard,
    system_type_id: opt(d.systemType),
    location: opt(d.location),
    name: opt(d.name),
    label: opt(d.label),
    outpost: opt(d.outpost),
    slots: Object.keys(slots).length ? slots : undefined,
  };
}

// The permissions a create from a standard needs: system:create alone while
// no slot is given a product; a product chosen for any slot needs the
// component set, and an address endpoint:create. Filling the slots of the system
// it makes needs no update right. The reads the walk offers
// products from do not block the create: without them every slot stays empty.
// The server's list is PlanNeeds in internal/storage/plan_rights.go. The Go test
// TestConsoleNeedsMatchTheRights fails when this one differs from it.
export function standardSystemNeeds(at: { chosen: boolean; address: boolean }): (readonly [string, string])[] {
  if (!at.chosen) return [["system", "create"]];
  const set: (readonly [string, string])[] = [["system", "create"], ["system", "read"], ["component", "create"], ["component", "read"]];
  return at.address ? [...set, ["endpoint", "create"]] : set;
}

// The quiet line a walk shows when the caller may not read what it offers
// products from, naming the reads; empty when it may.
export function pickingNote(productRead: boolean, typeRead: boolean): string {
  const lacking = [...(productRead ? [] : ["product:read"]), ...(typeRead ? [] : ["component_type:read"])];
  return lacking.length ? `Picking products needs ${lacking.join(" and ")}.` : "";
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// The note a success leaves: how many components landed and how many slots
// still need one. A create given no slots answers no empty_slots, so the walk
// passes the count it knows (every slot of the standard).
export function createdNote(made: { components?: unknown[] | null; empty_slots?: string[] | null }, emptyWhenNone = 0): string {
  const n = made.components?.length ?? 0;
  const empty = made.empty_slots?.length ?? (n === 0 ? emptyWhenNone : 0);
  const head = n ? `System created with ${plural(n, "component", "components")}.` : "System created.";
  return empty ? `${head} ${plural(empty, "slot is", "slots are")} still empty.` : head;
}
