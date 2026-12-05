import { api } from "../api/client";
import type { CreateSystemFromStandardInputBody, CreateSystemFromStandardOutputBody } from "../api/api.gen";

// Creating a system from a standard (#3291, ADR-3287): the system, built to a
// standard the fleet holds, and a component for every slot that pins exactly
// one product, assigned, in one write (POST /systems:createFromStandard). A
// slot with no pin, or several, lands empty. Everything below the fetch is
// pure, so the form's rules are unit-tested without a server.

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

// A slot as the create staffs it: the product it pins alone and how many of
// it, or a count of zero when it lands empty (no pin, or several). Of a
// choice the route staffs one alternate; the slot names its alternate so the
// preview can say so.
export type PinnedFill = { slot: string; label: string; count: number; product?: string; alternate?: string };

export function pinnedFills(slots: SlotLike[]): PinnedFill[] {
  return slots.map((r) => {
    const pins = r.pinned_products ?? [];
    const product = pins.length === 1 ? pins[0] : undefined;
    let count = 0;
    if (product) {
      count = Math.max(1, r.quorum);
      if (r.capacity != null && r.capacity < count) count = r.capacity;
    }
    return { slot: r.name, label: r.label || r.name, count, product, alternate: r.alternate };
  });
}

export type StandardSystemDraft = {
  standard: string;
  systemType: string;
  location: string;
  name: string;
  label: string;
  outpost: string;
  // Per slot, one address per component in order; an empty one leaves that
  // component unattached.
  addresses: Record<string, string[]>;
};

const opt = (s: string | undefined): string | undefined => (s && s.trim() ? s.trim() : undefined);

export function systemFromStandardBody(d: StandardSystemDraft): SystemFromStandardBody {
  const attach: Record<string, Record<string, string>[]> = {};
  for (const [slot, list] of Object.entries(d.addresses)) {
    // Keep the slot's components in order up to the last address given, so
    // the second can attach while the first does not.
    let last = -1;
    list.forEach((a, i) => { if (opt(a)) last = i; });
    if (last < 0) continue;
    attach[slot] = list.slice(0, last + 1).map((a): Record<string, string> => (opt(a) ? { [ADDRESS_INPUT]: a.trim() } : {}));
  }
  return {
    standard: d.standard,
    system_type: opt(d.systemType),
    location: opt(d.location),
    name: opt(d.name),
    label: opt(d.label),
    outpost: opt(d.outpost),
    attach: Object.keys(attach).length ? attach : undefined,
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
