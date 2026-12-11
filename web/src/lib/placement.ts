import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { EffectivePlacementOutputBody, OutpostBindingBody, PlacementBody, SetOutpostBindingBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";
import { useRead } from "./read";
import { locationsQuery } from "./locations";
import { componentsQuery } from "./components";
import { entityLabel } from "./entities";

// Placement (#3514): which outpost collects the endpoints under a location or a
// component. A binding is set once on an owner and everything under it uses it,
// unless a nearer owner or the endpoint's own pin says otherwise. This module is
// the data layer for the bindings and the plain words every surface says them in.

export type Placement = PlacementBody;
export type Binding = OutpostBindingBody;
export type BindingOwner = "location" | "component";

// The bindings the caller may read. With no location chosen yet, the platform's
// is the only one that can apply to what is being made. A caller who may read
// neither locations nor components gets a 403, which only means nothing to show.
export async function listOutpostBindings(): Promise<Binding[]> {
  const { data, error } = await api.GET("/outpost-bindings");
  if (error) return [];
  return data?.bindings ?? [];
}
export const outpostBindingsQuery = query(listOutpostBindings, "outpost-bindings");

export async function effectivePlacement(name: string): Promise<EffectivePlacementOutputBody> {
  const { data, error } = await api.GET("/components/{name}/effective-placement", { params: { path: { name } } });
  if (error) throw error;
  return data as EffectivePlacementOutputBody;
}
export const effectivePlacementQuery = query(effectivePlacement, "effective-placement");

// A location's answer, read from the server (it walks the tree and knows what
// the caller may read), in the same shape as a component's.
export async function locationEffectivePlacement(name: string): Promise<EffectivePlacementOutputBody> {
  const { data, error } = await api.GET("/locations/{name}/effective-placement", { params: { path: { name } } });
  if (error) throw error;
  return data as EffectivePlacementOutputBody;
}
export const locationEffectivePlacementQuery = query(locationEffectivePlacement, "location-effective-placement");

// bindingBody is the request for an outpost select's value: the server has a
// field of its own, never a blank outpost.
export function bindingBody(choice: string): SetOutpostBindingBody {
  return choice === SERVER_PIN ? { server_collects: true } : { outpost: choice };
}

export async function setBinding(kind: BindingOwner, name: string, choice: string): Promise<Binding> {
  const body = bindingBody(choice);
  const { data, error } =
    kind === "location"
      ? await api.PUT("/locations/{name}/outpost-binding", { params: { path: { name } }, body })
      : await api.PUT("/components/{name}/outpost-binding", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Binding;
}

export async function removeBinding(kind: BindingOwner, name: string): Promise<void> {
  const { error } =
    kind === "location"
      ? await api.DELETE("/locations/{name}/outpost-binding", { params: { path: { name } } })
      : await api.DELETE("/components/{name}/outpost-binding", { params: { path: { name } } });
  if (error) throw error;
}

// collectorPhrase says who collects: the outpost's name, or the server.
export function collectorPhrase(p: Pick<Placement, "outpost">): string {
  return p.outpost ?? "the server";
}

// sourcePhrase says where the answer was set. `label` is the owner's display
// name; the placement itself carries only its address, so a caller looks the
// label up (useSourceLabel) and the address stands in when it cannot.
function sourcePhrase(p: Placement, label?: string): string {
  // The address stands in when no display name could be looked up.
  const name = label ? label : p.source_name;
  switch (p.source) {
    case "pin":
      return "pinned on the endpoint";
    case "component":
      return name ? `set on ${name}` : "set on a component you cannot open";
    case "location":
      return name ? `set at ${name}` : "set at a location you cannot open";
    case "platform":
      return "set for the whole platform";
    default:
      return "the default";
  }
}

// placementPhrase: "outpost-a, set at Campus A", or "the server (the default)"
// when nothing is bound.
export function placementPhrase(p: Placement, label?: string): string {
  if (p.source === "default") return `${collectorPhrase(p)} (the default)`;
  return `${collectorPhrase(p)}, ${sourcePhrase(p, label)}`;
}

// placementLine is the phrase as a line of its own under a "Collected by"
// heading: "edge-hq, set at Headquarters", or "edge-hq, set at this location"
// when the binding is on the owner being read.
export function placementLine(p: Placement, label?: string, here?: BindingOwner): string {
  const text = here ? `${collectorPhrase(p)}, set ${here === "location" ? "at this location" : "on this component"}` : placementPhrase(p, label);
  return text.replace(/^the server/, "The server");
}

// inheritedLabel is the no-pin choice in an endpoint's outpost select: it names
// what the endpoint takes when it has no pin of its own.
export function inheritedLabel(p: Placement | undefined, label?: string): string {
  return p ? `Use what it inherits: ${placementPhrase(p, label)}` : "Use what it inherits";
}

// useSourceLabel is the display name of the location or component a placement
// was set on. Only the list the placement names is read, and only when it names
// one.
export function useSourceLabel(p: () => Placement | undefined): () => string | undefined {
  const locations = useRead(locationsQuery, () => p()?.source === "location" && !!p()?.source_id && ([] as const));
  const components = useRead(componentsQuery, () => p()?.source === "component" && !!p()?.source_id && ([] as const));
  return () => {
    const x = p();
    if (!x?.source_id) return undefined;
    const rows = x.source === "location" ? locations.data : x.source === "component" ? components.data : undefined;
    const row = (rows as { id: string; name: string; label?: string }[] | undefined)?.find((r) => r.id === x.source_id);
    return row ? entityLabel(row) : undefined;
  };
}
