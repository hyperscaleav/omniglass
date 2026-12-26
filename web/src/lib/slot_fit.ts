import type { ComponentType } from "./component_types";
import type { Product } from "./products";
import type { Standard } from "./standards";
import type { EffectiveSlot } from "./system_slots";
import { entityLabel } from "./entities";

// What a slot will take, judged in the console so its lists can put what fits
// first and grey the rest with why (#4009). It is the server's rule
// (internal/storage, slotShortfall and childStandardAccepted), and the two are
// held to one table of cases, slot_fit.fixture.json. The server still decides:
// where the console cannot judge (a catalog not read yet, or not readable) it
// greys nothing. Each answer is why the slot will not take it, or null.

export type FitCatalog = {
  types?: Pick<ComponentType, "id" | "name" | "label" | "parent_id">[];
  products?: (Pick<Product, "id" | "name" | "label" | "component_type_id"> & Partial<Pick<Product, "kind">>)[];
};

type Guard = Partial<Pick<EffectiveSlot, "accepted_types" | "accepted_type_ids" | "pinned_products" | "pinned_product_ids" | "accepted_standards" | "accepted_standard_ids">>;

// The reason names what the slot takes, by label, and by name where the
// catalog has no row for one.
function takesOnly(ids: string[], names: string[], rows: { id: string; name: string; label?: string }[] | undefined): string {
  const words = ids.map((id, i) => entityLabel(rows?.find((r) => r.id === id) ?? { name: names[i] ?? id }));
  return `slot takes only ${words.join(" or ")}`;
}

// within reports whether a type is one of these or sits under one.
function within(id: string, wanted: string[], types: NonNullable<FitCatalog["types"]>): boolean {
  const seen = new Set<string>();
  for (let at: string | undefined = id; at && !seen.has(at); at = types.find((t) => t.id === at)?.parent_id) {
    if (wanted.includes(at)) return true;
    seen.add(at);
  }
  return false;
}

// componentMisfit judges the type first, then the pinned products, as the
// server does.
export function componentMisfit(slot: Guard, component: { product_id?: string }, catalog: FitCatalog): string | null {
  const types = slot.accepted_type_ids ?? [];
  const pins = slot.pinned_product_ids ?? [];
  if (!component.product_id) return null;
  if (types.length && catalog.types) {
    const product = catalog.products?.find((p) => p.id === component.product_id);
    if (product && !within(product.component_type_id, types, catalog.types)) {
      return takesOnly(types, slot.accepted_types ?? [], catalog.types);
    }
  }
  if (pins.length && !pins.includes(component.product_id)) {
    return takesOnly(pins, slot.pinned_products ?? [], catalog.products);
  }
  return null;
}

export function systemMisfit(slot: Guard, system: { standard_id?: string }, standards: Pick<Standard, "id" | "name" | "label">[] | undefined): string | null {
  const wanted = slot.accepted_standard_ids ?? [];
  if (!wanted.length || (system.standard_id && wanted.includes(system.standard_id))) return null;
  return takesOnly(wanted, slot.accepted_standards ?? [], standards);
}

// serviceUnlinked is the last thing the server checks: a service (a component
// whose product's kind is service) fills a slot only through its live link to
// the system (#3756). Any other component is not held to it. linked holds the
// ids of the services with such a link; where it is not known (not read yet, or
// not readable) or the product is not, nothing is greyed and the server decides.
export function serviceUnlinked(component: { id: string; product_id?: string }, catalog: FitCatalog, linked: ReadonlySet<string> | undefined): string | null {
  if (!linked || !component.product_id) return null;
  const product = catalog.products?.find((p) => p.id === component.product_id);
  return product?.kind === "service" && !linked.has(component.id) ? "no link to this system" : null;
}
