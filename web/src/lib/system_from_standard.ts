import { api } from "../api/client";
import type { CreateSystemFromStandardInputBody, CreateSystemFromStandardOutputBody } from "../api/api.gen";

// Creating a system from a standard (#3289, #3291, ADR-3287): the system,
// built to a standard the fleet holds, and a component of the product the
// operator chose for each slot, assigned, in one write (POST
// /systems:createFromStandard). A slot left without a product lands empty.
// Everything below the fetch is pure, so the form's rules are unit-tested
// without a server.

export type SystemFromStandardBody = CreateSystemFromStandardInputBody;
export type SystemFromStandardResult = CreateSystemFromStandardOutputBody;

export async function createSystemFromStandard(body: SystemFromStandardBody): Promise<SystemFromStandardResult> {
  const { data, error } = await api.POST("/systems:createFromStandard", { body });
  if (error) throw error;
  return data as SystemFromStandardResult;
}

// The driver input an address rides on (template.AddressInput in Go).
const ADDRESS_INPUT = "host";

type SlotLike = { name: string; label?: string; quorum: number; capacity?: number; pinned_products?: string[] | null; alternate?: string };

// What a slot offers the operator (ruled 2026-12-05): its pinned products when
// it pins any, else every product of a type it accepts (or a subtype of one),
// else every product. A slot pinning exactly one product comes pre-selected.
type ProductLike = { name: string; label?: string; component_type: string };
type TypeLike = { name: string; parent?: string };

function within(type: string, accepted: string, types: TypeLike[]): boolean {
  const parent = new Map(types.map((t) => [t.name, t.parent]));
  for (let cur: string | undefined = type, hops = 0; cur && hops < 64; cur = parent.get(cur), hops++) {
    if (cur === accepted) return true;
  }
  return false;
}

export function slotProducts<P extends ProductLike>(slot: SlotLike & { accepted_types?: string[] | null }, products: P[], types: TypeLike[]): P[] {
  const pins = slot.pinned_products ?? [];
  if (pins.length) return pins.map((n) => products.find((p) => p.name === n)).filter((p): p is P => !!p);
  const accepted = slot.accepted_types ?? [];
  if (!accepted.length) return products;
  return products.filter((p) => accepted.some((a) => within(p.component_type, a, types)));
}

export function preselected(slot: SlotLike): string {
  const pins = slot.pinned_products ?? [];
  return pins.length === 1 ? pins[0] : "";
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
    standard: d.standard,
    system_type: opt(d.systemType),
    location: opt(d.location),
    name: opt(d.name),
    label: opt(d.label),
    outpost: opt(d.outpost),
    slots: Object.keys(slots).length ? slots : undefined,
  };
}

// The permissions the route asks for beyond its gate: every piece it writes
// is written as the caller.
export function standardSystemNeeds(address: boolean): (readonly [string, string])[] {
  const set: (readonly [string, string])[] = [["system", "create"], ["system", "read"], ["system", "update"], ["component", "create"], ["component", "update"]];
  return address ? [...set, ["endpoint", "create"]] : set;
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// The note a success leaves: how many components landed and how many slots
// still need one.
export function createdNote(made: { components?: unknown[] | null; empty_slots?: string[] | null }): string {
  const n = made.components?.length ?? 0;
  const empty = made.empty_slots?.length ?? 0;
  const head = n ? `System created with ${plural(n, "component", "components")}.` : "System created.";
  return empty ? `${head} ${plural(empty, "slot has", "slots have")} no component yet.` : head;
}
