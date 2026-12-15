import { api } from "../api/client";
import type { ListRelationshipTypesOutputBody, ListSystemRelationshipsOutputBody, RelationshipBody } from "../api/api.gen";
import { query } from "@solidjs/router";

// The relationships a system is in (#3632, Epic #3624): thin typed wrappers
// over the generated client. A relationship joins an upstream (for an
// observation, the service that observes) to a downstream (the system
// observed). The panel reads them from the system's side, so each row says
// what the type calls the downstream end, such as "observed by".

export type Relationship = RelationshipBody;
export type SystemRelationships = ListSystemRelationshipsOutputBody;
export type RelationshipTypes = ListRelationshipTypesOutputBody;

export const systemRelationshipsQuery = query(listSystemRelationships, "system-relationships");
export const relationshipTypesQuery = query(listRelationshipTypes, "relationship-types");

export async function listSystemRelationships(system: string): Promise<SystemRelationships> {
  const { data, error } = await api.GET("/systems/{name}/relationships", { params: { path: { name: system } } });
  if (error) throw error;
  return data as SystemRelationships;
}

export async function listRelationshipTypes(): Promise<RelationshipTypes> {
  const { data, error } = await api.GET("/relationship-types");
  if (error) throw error;
  return data as RelationshipTypes;
}

// downstreamVerb is how a type reads from its downstream end ("observed by"),
// the type's own name until the types have loaded.
export function downstreamVerb(types: RelationshipTypes | undefined, type: string): string {
  const hit = (types?.relationship_types ?? []).find((t) => t.name === type);
  return hit?.downstream_verb || type;
}

// upstreamHref is where the upstream's own page is.
export const upstreamHref = (r: Relationship) => (r.upstream_kind === "system" ? `/systems/${r.upstream_id}` : `/components/${r.upstream_id}`);
