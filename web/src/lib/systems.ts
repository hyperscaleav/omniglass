import { api } from "../api/client";
import { nameCheckOf, type NameCheck } from "./namecheck";
import { query } from "@solidjs/router";

// The systems data layer: thin typed wrappers over the generated client. Systems
// form a tree (parent_id) and are placed at a location. Components reference a
// primary system by id; the Components page consumes this list to resolve those
// ids to readable names and to populate the system picker.
//
// A system optionally conforms to a STANDARD (the contract that declares its
// property contract, the system-side counterpart of a product). It is optional: a
// one-off system that conforms to no standard is first class.
//
// It is separately classified by a SYSTEM_TYPE: what it is for (meeting,
// teaching, signage). The two answer different questions,
// and a fleet can hold many standards under one type. Also optional
// while the column is nullable.
export type System = {
  id: string;
  name: string;
  label?: string;
  // The LABEL's pen (#682/#683): true means the platform rendered this display
  // name from a label rule, false means an operator typed it. Read-only; the
  // console reads it through lib/entities so nothing branches on it by hand.
  label_generated?: boolean;
  // The standard it conforms to, in both forms (api/systems.go): standard is
  // the name an operator reads, standard_id the uuid it resolves to.
  standard?: string;
  standard_id?: string;
  // The system type, in both forms: system_type is the name an
  // operator reads, system_type_id the uuid it resolves to.
  system_type?: string;
  system_type_id?: string;
  location?: string;
  // location_id and parent_id are the placement's uuids, the stable handles
  // the tree builder keys and resolves on (#627: name uniqueness is scoped
  // to placement, so two systems can now legally share a name and only the
  // uuid tells them apart).
  // An id is absent where the reader may not open that row; its name and label
  // are always there (#3869).
  location_id?: string;
  location_label?: string;
  parent?: string;
  parent_id?: string;
  parent_label?: string;
  // How many components are bound into this system, from membership rather than
  // any pointer on the component: membership is what says a component is in a
  // system, and reading it elsewhere is how a fully staffed system reported zero.
  member_count: number;
  // path/path_segments/renders (#627 Task 15): the dotted address and its two
  // display-only compact forms, set on a GET or LIST response (empty on a
  // create/update/move/rename response; a subsequent list refetch fills it).
  path?: string;
  path_segments?: string[];
  renders?: { dash: string; bare: string };
  actions?: string[];
  effective_tags?: Record<string, string>;
};

export const systemsQuery = query(listSystems, "systems");

export async function listSystems(): Promise<System[]> {
  const { data, error } = await api.GET("/systems");
  if (error) throw error;
  return (data?.systems ?? []) as System[];
}


export type CreateSystem = {
  // Optional (#686, #688): omit it and the platform mints "<stem>-<n>" from the
  // system_type's stem, suppressing the ordinal on the first of that stem in the
  // placement bucket. Posting "" is not the same request and the API refuses it
  // against the entity-name pattern, so a create form sends undefined.
  name?: string;
  // Omit for a one-off system that conforms to no standard.
  standard_id?: string;
  // Omit to leave the system unclassified.
  system_type_id?: string;
  label?: string;
  parent?: string;
  location?: string;
  // The create form's name precondition (#702, and its review): the NAME the
  // form previewed and locked its name field on. Omitted unless the platform is
  // naming the row. It asserts what the row will be called and never sets it, so
  // the row stays name_generated; the name carries the stem, the suppression and
  // the number, so a type edited under the open form invalidates the claim where
  // the ordinal alone would not. A create that would land a different name is
  // refused with a 409 the form recovers from by re-reading the draft.
  expected_name?: string;
};

export async function createSystem(body: CreateSystem): Promise<System> {
  const { data, error } = await api.POST("/systems", { body });
  if (error) throw error;
  return data as System;
}

// Both classifier fields follow the API's three-state convention: omitted
// leaves the field alone, "" clears it, a name sets it.
export type UpdateSystem = {
  label?: string;
  standard_id?: string;
  system_type_id?: string;
};

export async function updateSystem(name: string, body: UpdateSystem): Promise<System> {
  const { data, error } = await api.PATCH("/systems/{name}", { params: { path: { name } }, body });
  if (error) throw error;
  return data as System;
}

// A rename is its own call, not a field on the patch body. The API gates it with
// `<resource>:rename` rather than `<resource>:update`, because moving a name breaks
// stored references and is worth being able to withhold on its own.
export async function renameSystem(name: string, to: string): Promise<System> {
  const { data, error } = await api.POST("/systems/{name}:rename", { params: { path: { name } }, body: { name: to } });
  if (error) throw error;
  return data as System;
}

// A move is its own call, not a field on the patch body (#1804): the API gates
// it with `system:move` rather than `system:update`, because a placement change
// is an authorization act. Both fields are three-state: omitted is unchanged,
// "" clears, a name (or uuid) sets. `parent` re-parents inside the system tree
// and is cycle-guarded by the server; `location` relocates. At least one is
// required (the server 422s neither).
export type MoveSystem = { location?: string; parent?: string };

export async function moveSystem(name: string, body: MoveSystem): Promise<System> {
  const { data, error } = await api.POST("/systems/{name}:move", { params: { path: { name } }, body });
  if (error) throw error;
  return data as System;
}

export type { NameCheck } from "./namecheck";

// checkSystemRename checks a typed name the way the rename would take it: the
// rename itself with validate_only, which writes nothing (#3008, namecheck.ts).
export async function checkSystemRename(name: string, to: string): Promise<NameCheck> {
  const { error } = await api.POST("/systems/{name}:rename", { params: { path: { name } }, body: { name: to, validate_only: true } });
  return nameCheckOf(error, to);
}

export async function deleteSystem(name: string): Promise<void> {
  const { error } = await api.DELETE("/systems/{name}", { params: { path: { name } } });
  if (error) throw error;
}
