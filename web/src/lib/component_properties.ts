import { query } from "@solidjs/router";
import { keyPrefix } from "./read";
import {
  ownerProperties,
  ownerPropertiesQuery,
  systemPropertiesLive,
  type EffectiveProperty,
} from "./owner_properties";

// The component arc of the owner-properties layer, in component language: a
// component's contract comes from the PRODUCT it is an instance of. The logic is
// owner-generic (lib/owner_properties), so the component, system, and location
// arcs cannot drift; these wrappers keep the component call sites reading as what
// they address.

export type { EffectiveProperty };

export const effectiveProperties = (component: string): Promise<EffectiveProperty[]> =>
  ownerProperties("component", component);

export const effectivePropertiesQuery = query(effectiveProperties, "component-properties");

// ownerPropertiesKeys is every read of one owner's properties, for revalidate:
// the owner's own, and for a component the effective read too.
export const ownerPropertiesKeys = (kind: "component" | "system" | "location", name: string): string[] => [
  keyPrefix(ownerPropertiesQuery, kind, name),
  ...(kind === "component" ? [keyPrefix(effectivePropertiesQuery, name)] : []),
  ...(kind === "system" ? [keyPrefix(systemPropertiesLive, name)] : []),
];

