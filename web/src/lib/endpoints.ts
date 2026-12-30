import { api } from "../api/client";
import { entityLabel } from "./entities";
import type { FilterKey } from "./predicate";
import { query } from "@solidjs/router";
import type { Placement } from "./placement";

// The endpoints data layer: thin typed wrappers over the generated client, so
// the surfaces stay declarative and unit-testable against a mocked fetch.
// Shapes follow the OpenAPI (see api/endpoints.go, endpointBody). An endpoint is
// a connection on a component (or a server-hosted one): a transport (icmp, tcp,
// ...), an optional outpost placement, and address/target settings in params (jsonb).
export type EndpointParams = { target?: string; port?: number | string } & Record<string, unknown>;

// EndpointSecret is one secret input with the secret the endpoint holds (#820).
// Only a ready one is sent to the outpost.
export type EndpointSecret = { input: string; name?: string; state: "ready" | "deleted" | "does_not_apply" | "pick_again" };

// SECRET_STATE is what a held secret reads when the endpoint cannot use it.
export const SECRET_STATE: Record<EndpointSecret["state"], string> = {
  ready: "",
  deleted: "deleted",
  does_not_apply: "does not apply",
  pick_again: "pick again",
};

export type Endpoint = {
  id: string;
  name: string;
  // The friendly string an operator reads, and the only identity string an
  // operator types on an endpoint: the name is derived from the transport, so
  // two ssh endpoints on one component are told apart by this and nothing else.
  label?: string;
  transport: string;
  component?: string;
  // component_id is the owning component's uuid, the stable handle
  // (component names are scoped to placement, #627 Task 10, so a name
  // comparison across an unrelated component list is not reliably unique).
  component_id?: string;
  // The outpost it is pinned to; placement says who collects it (#3514).
  outpost?: string;
  // Who collects the endpoint, and where that came from: its own pin, a binding
  // on its component or a location above it, the platform's, or the default.
  // Absent for a webhook, which the server receives.
  placement?: Placement;
  // Who collects the endpoint (#3513): its outpost, the server (no outpost, or
  // pinned to it), or none (no outpost and server collection is off).
  collected_by?: "outpost" | "server" | "none";
  pinned_to_server?: boolean;
  collection_note?: string;
  params?: EndpointParams;
  // Set when the endpoint was authored by a driver attach (#813): the driver's
  // name and uuid, and the effective inputs supplied at attach (a secret input is
  // its secret's name, never its value, and is absent when the endpoint cannot
  // use that secret: secrets says why).
  driver?: string;
  driver_id?: string;
  inputs?: Record<string, string>;
  secrets?: EndpointSecret[];
  // A management path (a BMC) that answers through a reboot of its device.
  out_of_band?: boolean;
};

export const endpointsQuery = query(listEndpoints, "endpoints");

// The transports the platform speaks: a code registry the binary ships
// (ADR-0073), read from GET /transports rather than restated here, so the
// picker can never drift from what the server refuses.
export type Transport = { name: string; description: string; held: boolean; built: boolean };

export const transportsQuery = query(listTransports, "transports");

export async function listTransports(): Promise<Transport[]> {
  const { data, error } = await api.GET("/transports");
  if (error) throw error;
  return (data?.transports ?? []) as Transport[];
}

// endpointTarget renders an endpoint's probed address from its params, mirroring
// the reachability read's addressFromParams: the target, with :port appended when
// params carry a separate one. Empty when there is no target (real field only).
export function endpointTarget(i: Endpoint): string {
  const t = i.params?.target;
  if (!t) return "";
  const p = i.params?.port;
  return p !== undefined && p !== "" ? `${t}:${p}` : t;
}

export async function listEndpoints(): Promise<Endpoint[]> {
  const { data, error } = await api.GET("/endpoints");
  if (error) throw error;
  return (data?.endpoints ?? []) as Endpoint[];
}

export async function getEndpoint(id: string): Promise<Endpoint> {
  const { data, error } = await api.GET("/endpoints/{endpoint}", { params: { path: { endpoint: id } } });
  if (error) throw error;
  return data as Endpoint;
}

// The endpoint is transport-named: its name is DERIVED server-side from its
// transport, so the create body carries no name. It carries a LABEL, though, and
// that is the point: the label is the only identity string an operator types
// here, so it has to be settable at create rather than on a following patch (#613).
export type CreateEndpoint = {
  // Exactly one of transport (a bare probe endpoint) or driver (an attach).
  transport?: string;
  label?: string;
  component?: string;
  outpost?: string;
  // Pin the endpoint to the server (#3513); not with an outpost.
  pinned_to_server?: boolean;
  params?: EndpointParams;
  // Attach: the driver (by name) whose spec derives the transport, params, and
  // tasks, and the inputs its spec declares.
  driver?: string;
  inputs?: Record<string, string>;
};

export async function createEndpoint(body: CreateEndpoint): Promise<Endpoint> {
  const { data, error } = await api.POST("/endpoints", { body });
  if (error) throw error;
  return data as Endpoint;
}

// The outpost placement, the params and the label are mutable after creation (name,
// transport, and owning component are set at creation). An empty label clears it;
// omitting it leaves it alone. Addressed by the surrogate id.
// A driver-attached endpoint also takes its inputs in place (#1061).
export type UpdateEndpoint = { outpost?: string; pinned_to_server?: boolean; params?: EndpointParams; label?: string; inputs?: Record<string, string> };

export async function updateEndpoint(id: string, body: UpdateEndpoint): Promise<Endpoint> {
  const { data, error } = await api.PATCH("/endpoints/{endpoint}", { params: { path: { endpoint: id } }, body });
  if (error) throw error;
  return data as Endpoint;
}

export async function deleteEndpoint(id: string): Promise<void> {
  const { error } = await api.DELETE("/endpoints/{endpoint}", { params: { path: { endpoint: id } } });
  if (error) throw error;
}

// The faceted-search fields the shared FilterBar/ListShell drives: name (substring,
// the default), transport (exact), and component (exact). Matching is client-side
// over the loaded rows via lib/predicate.
export const endpointFilterKeys: FilterKey<Endpoint>[] = [
  { key: "name", type: "string", hint: "substring", get: (i) => `${entityLabel(i)} ${i.name}` },
  { key: "transport", type: "string", hint: "exact", get: (i) => i.transport, values: (rows) => [...new Set(rows.map((r) => r.transport))].sort() },
  { key: "component", type: "string", hint: "exact", get: (i) => i.component ?? "", values: (rows) => [...new Set(rows.map((r) => r.component).filter(Boolean) as string[])].sort() },
];
