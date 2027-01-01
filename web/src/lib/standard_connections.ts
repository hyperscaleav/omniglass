import { query } from "@solidjs/router";
import { api } from "../api/client";
import type { CreateStandardConnectionInputBody, SetConnectionChoiceInputBody, StandardConnectionBody, SystemConnectionBody, UpdateStandardConnectionInputBody } from "../api/api.gen";
import type { CatalogIdRef } from "./catalog_key";
import { CONNECTION_KINDS } from "./connections.gen";
import { entityLabel } from "./entities";
import { keyPrefix } from "./read";
import { liveRead } from "./live";

// The connections a standard declares between its slots, and the ones a system
// has (#3809). Declaring changes no built system: each shows the connection the
// standard now expects, and applying makes it.

export type DeclaredConnection = StandardConnectionBody;
export type SystemConnection = SystemConnectionBody;

export const standardConnectionsQuery = query((id: string, namespace: string) => standardConnections({ namespace, id }), "standard-connections");

const SYSTEM_CONNECTIONS = "system-connections";
// The system page's read: fresh over the tab's stream on the system's topic.
export const systemConnectionsLive = liveRead(SYSTEM_CONNECTIONS, (name: string) => systemConnections(name), (name) => [`system:${name}`]);
export const systemConnectionsKey = (name: string): string => keyPrefix(systemConnectionsLive, name);

export async function standardConnections(ref: CatalogIdRef): Promise<DeclaredConnection[]> {
  const { data, error } = await api.GET("/standards/{namespace}/{id}/connections", { params: { path: { namespace: ref.namespace, id: ref.id } } });
  if (error) throw error;
  return (data?.connections ?? []) as DeclaredConnection[];
}

export async function declareConnection(ref: CatalogIdRef, body: CreateStandardConnectionInputBody): Promise<void> {
  const { error } = await api.POST("/standards/{namespace}/{id}/connections", { params: { path: { namespace: ref.namespace, id: ref.id } }, body });
  if (error) throw error;
}

export async function changeConnectionPorts(ref: CatalogIdRef, connection: string, body: UpdateStandardConnectionInputBody): Promise<void> {
  const { error } = await api.PATCH("/standards/{namespace}/{id}/connections/{connection}", { params: { path: { namespace: ref.namespace, id: ref.id, connection } }, body });
  if (error) throw error;
}

export async function withdrawConnection(ref: CatalogIdRef, connection: string): Promise<void> {
  const { error } = await api.DELETE("/standards/{namespace}/{id}/connections/{connection}", { params: { path: { namespace: ref.namespace, id: ref.id, connection } } });
  if (error) throw error;
}

export async function systemConnections(name: string): Promise<SystemConnection[]> {
  const { data, error } = await api.GET("/systems/{name}/connections", { params: { path: { name } } });
  if (error) throw error;
  return (data?.connections ?? []) as SystemConnection[];
}

export async function applyConnections(name: string): Promise<void> {
  const { error } = await api.POST("/systems/{name}:applyConnections", { params: { path: { name } } });
  if (error) throw error;
}

// chooseConnection says how this system differs from one line of its standard.
export async function chooseConnection(name: string, line: string, body: SetConnectionChoiceInputBody): Promise<void> {
  const { error } = await api.PATCH("/systems/{name}/connection-choices/{line}", { params: { path: { name, line } }, body });
  if (error) throw error;
}

// followStandard drops the system's choice for a line.
export async function followStandard(name: string, line: string): Promise<void> {
  const { error } = await api.DELETE("/systems/{name}/connection-choices/{line}", { params: { path: { name, line } } });
  if (error) throw error;
}

export const kindOf = (name: string) => CONNECTION_KINDS.find((k) => k.name === name);

export const kindLabel = (name: string): string => entityLabel(kindOf(name) ?? { name });

// portText is a port as a row says it: "outlet 4", "port ge1", or nothing.
export const portText = (kind: string, port?: string): string => (port ? `${kindOf(kind)?.portWord ?? "port"} ${port}` : "");

// A connection added on this system has no label: a row without one was.
export const SOURCE_WORDS: Partial<Record<SystemConnection["source"], string>> = {
  from_standard: "From the standard",
  changed_here: "Changed here",
  not_wired_here: "Not wired here",
};
