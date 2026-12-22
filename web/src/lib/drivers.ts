import { api } from "../api/client";
import type { CatalogIdRef } from "./catalog_key";
import type { DriverStarBody } from "../api/api.gen";
import { query } from "@solidjs/router";

// The drivers data layer: thin typed wrappers over the generated client for the
// driver catalog (the driver picker on the product form). A driver is the
// implementation that gets/emits/sets a product's signals. It carries a uuid
// (the stable handle that survives a rename) and a kebab name (the handle an
// operator reads and types, renameable); official (seed-owned) rows are
// read-only past creation, refused server-side on update/delete.

// The declarative spec body a driver may carry (#813): data, not code, the
// menu one generic engine interprets. Shapes follow the wire
// (internal/driver/spec.go); render-only here, authored via the API.
export type DriverSpecInput = {
  name: string;
  kind: "string" | "number" | "secret";
  secret_type?: string;
  required?: boolean;
  default?: string;
};
// An emit's name is optional on the wire (internal/driver/spec.go's Emit): a
// log line emit carries its message and severity and no name, so it lands
// under no catalog key. Typed optional so every reader has to say what a
// nameless emit means to it.
type DriverExtract = { oid?: string; regex?: string; jsonpath?: string; key?: string };
type DriverTransform = { cast?: string; scale?: number; map?: Record<string, string> };
type DriverField = { value?: string; extract?: DriverExtract; transform?: DriverTransform };
export type DriverEmit = {
  name?: string;
  extract?: DriverExtract;
  transform?: DriverTransform;
  message?: DriverField;
  log?: { severity?: DriverField; facility?: DriverField; source?: string };
};
// emitKey splits an emit's name into the catalog key it lands under and the
// instance its `name[instance]` suffix names (#1252), "" for none. The server
// refuses a malformed suffix at the spec's write (driver.SplitEmitName), so
// a name that does not end in one is read whole.
export function emitKey(name: string): { key: string; instance: string } {
  const open = name.lastIndexOf("[");
  if (open > 0 && name.endsWith("]") && open < name.length - 2) {
    return { key: name.slice(0, open), instance: name.slice(open + 1, -1) };
  }
  return { key: name, instance: "" };
}

// emitLabel is the chip an emit draws (#2904): its name, or, for a log line
// emit (no name since ADR-2877), what it is. Never empty.
export function emitLabel(em: DriverEmit): string {
  if (em.name) return em.name;
  return em.log ? "log line" : "emit";
}

export type DriverMatch = {
  prefix?: string;
  regex?: string;
  event?: string;
  field?: { path: string; equals?: string; regex?: string };
  header?: { name: string; equals?: string; regex?: string };
};

// listenerClaim words what a listener claims, on the transport it rides
// (#2904): a line transport reads lines, a websocket frames, an http push or
// stream messages. Each rule the match carries adds a clause; a rule it lacks
// is never printed.
export function listenerClaim(transport: string, m: DriverMatch): string {
  const unit = transport === "websocket" || transport === "wss" ? "frames" : ["http", "https", "webhook", "sse"].includes(transport) ? "messages" : "lines";
  const is = (what: string, equals?: string, regex?: string) => (equals !== undefined && equals !== "" ? `${what} equals "${equals}"` : regex ? `${what} matches ${regex}` : what);
  const clauses: string[] = [];
  if (m.prefix) clauses.push(`starting "${m.prefix}"`);
  if (m.regex) clauses.push(`matching ${m.regex}`);
  if (m.event) clauses.push(`of event "${m.event}"`);
  if (m.field) clauses.push(`whose ${is(m.field.path, m.field.equals, m.field.regex)}`);
  if (m.header) clauses.push(`whose header ${is(m.header.name, m.header.equals, m.header.regex)}`);
  if (clauses.length === 0) return "claims what arrives";
  return `claims ${unit} ${clauses.join(" and ")}`;
}

export type DriverSpec = {
  version: number;
  // Left out by a driver that only receives what its service pushes (#3633).
  transport?: string;
  inputs?: DriverSpecInput[];
  polls?: { name: string; schedule: { every: string }; request: Record<string, unknown>; emits: DriverEmit[] }[];
  listeners?: { name: string; arm?: string[]; match: DriverMatch; emits: DriverEmit[] }[];
  commands?: { command_type: string; request: Record<string, unknown> }[];
  // A held session's login step, when the driver declares one.
  session?: Record<string, unknown>;
  // "server" when the server collects every endpoint of this driver (#3555).
  collector?: string;
};

export type Driver = {
  // The namespace the row lives in (ADR-0318): builtin shipped, local the operator's.
  namespace: string;
  id: string;
  name: string;
  label: string;
  official: boolean;
  version?: string;
  // The declarative body; absent on a stub that cannot be attached yet.
  spec?: DriverSpec;
  // The keys the spec stars, resolved on read (#3069), in declared order.
  stars?: DriverStarBody[] | null;
};

// attachable: whether a driver can be attached to an endpoint. A stub has no
// spec, and one that only receives what its service pushes (#3633) names no
// transport, so the server refuses both.
export const attachable = (d: Driver): boolean => !!d.spec?.transport;

// onlyReceives: whether a driver only receives what its service pushes.
export const onlyReceives = (d: Driver): boolean => !!d.spec && !d.spec.transport;

export const driversQuery = query(listDrivers, "drivers");

export async function listDrivers(): Promise<Driver[]> {
  const { data, error } = await api.GET("/drivers");
  if (error) throw error;
  return (data?.drivers ?? []) as Driver[];
}

export type CreateDriver = {
  // The name. The uuid is the database's to mint.
  name: string;
  label: string;
  version?: string;
};

export async function createDriver(body: CreateDriver): Promise<Driver> {
  const { data, error } = await api.POST("/drivers", { body });
  if (error) throw error;
  return data as Driver;
}

export type UpdateDriver = {
  label?: string;
  version?: string;
};

export async function updateDriver(ref: CatalogIdRef, body: UpdateDriver): Promise<Driver> {
  const { data, error } = await api.PATCH("/drivers/{namespace}/{id}", { params: { path: { namespace: ref.namespace, id: ref.id } }, body });
  if (error) throw error;
  return data as Driver;
}

export async function deleteDriver(ref: CatalogIdRef): Promise<void> {
  const { error } = await api.DELETE("/drivers/{namespace}/{id}", { params: { path: { namespace: ref.namespace, id: ref.id } } });
  if (error) throw error;
}
