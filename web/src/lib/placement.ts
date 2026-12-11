import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { EffectivePlacementOutputBody, OutpostBindingBody, PlacementBody, SetOutpostBindingBody } from "../api/api.gen";
import { SERVER_PIN } from "./outposts";

// Placement (#3514): which outpost collects the endpoints under a location or a
// component. A binding is set once on an owner and everything under it uses it,
// unless a nearer owner or the endpoint's own pin says otherwise. This module is
// the data layer for the bindings and the plain words every surface says them in.

export type Placement = PlacementBody;
export type Binding = OutpostBindingBody;
export type BindingOwner = "location" | "component";

// Every binding the caller may read. A caller who may read neither locations nor
// components gets a 403, which only means there is nothing to show.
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

function sourcePhrase(p: Placement): string {
  switch (p.source) {
    case "pin":
      return "pinned on the endpoint";
    case "component":
      return p.source_name ? `set on the component ${p.source_name}` : "set on a component you cannot open";
    case "location":
      return p.source_name ? `set at the location ${p.source_name}` : "set at a location you cannot open";
    case "platform":
      return "set for the whole platform";
    default:
      return "the default";
  }
}

// placementPhrase: "outpost-a, set at the location Campus A", or "the server
// (the default)" when nothing is bound.
export function placementPhrase(p: Placement): string {
  if (p.source === "default") return `${collectorPhrase(p)} (the default)`;
  return `${collectorPhrase(p)}, ${sourcePhrase(p)}`;
}

// inheritedLabel is the no-pin choice in an endpoint's outpost select: it names
// what the endpoint takes when it has no pin of its own.
export function inheritedLabel(p: Placement | undefined): string {
  return p ? `Use what it inherits: ${placementPhrase(p)}` : "Use what it inherits";
}

type LocationNode = { id: string; name: string; parent_id?: string };

// resolveLocationPlacement works out, from the bindings the caller can read, who
// collects what is placed at a location: the nearest location binding up the
// tree, else the platform's, else the server by default. It is the same walk the
// server does for a component, which has no read of its own for a bare location.
export function resolveLocationPlacement(locationId: string, locations: LocationNode[], bindings: Binding[]): Placement {
  const byId = new Map(locations.map((l) => [l.id, l]));
  const onLocation = new Map(bindings.filter((b) => b.owner_kind === "location" && b.owner_id).map((b) => [b.owner_id!, b]));
  const seen = new Set<string>();
  for (let at = byId.get(locationId); at && !seen.has(at.id); at = at.parent_id ? byId.get(at.parent_id) : undefined) {
    seen.add(at.id);
    const b = onLocation.get(at.id);
    if (b) return withoutBlank({ outpost: b.outpost, source: "location", source_id: at.id, source_name: at.name });
  }
  const platform = bindings.find((b) => b.owner_kind === "platform");
  if (platform) return withoutBlank({ outpost: platform.outpost, source: "platform" });
  return { source: "default" };
}

function withoutBlank(p: Placement): Placement {
  return Object.fromEntries(Object.entries(p).filter(([, v]) => v !== undefined)) as Placement;
}
