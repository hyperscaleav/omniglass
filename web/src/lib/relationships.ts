import { api } from "../api/client";
import type { ListSystemRelationshipsOutputBody, RelationshipBody } from "../api/api.gen";
import { query } from "@solidjs/router";

// The relationships a system is in (#3632, Epic #3624): thin typed wrappers
// over the generated client. A relationship joins an upstream (for an
// observation, the service that observes) to a downstream (the system
// observed). The panel reads them from the system's side, so each row says
// what the type calls the downstream end, such as "observed by".

export type Relationship = RelationshipBody;
export type SystemRelationships = ListSystemRelationshipsOutputBody;

export const systemRelationshipsQuery = query(listSystemRelationships, "system-relationships");

export async function listSystemRelationships(system: string): Promise<SystemRelationships> {
  const { data, error } = await api.GET("/systems/{name}/relationships", { params: { path: { name: system } } });
  if (error) throw error;
  return data as SystemRelationships;
}

// upstreamHref is where the upstream's own page is.
export const upstreamHref = (r: Relationship) => (r.upstream_kind === "system" ? `/systems/${r.upstream_id}` : `/components/${r.upstream_id}`);
