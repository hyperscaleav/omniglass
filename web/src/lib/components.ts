import { api } from "../api/client";
import type { HistoryLost } from "./delete_warning";
import { nameCheckOf, type NameCheck } from "./namecheck";
import { query } from "@solidjs/router";

// The components data layer: thin typed wrappers over the generated client, so
// the page stays declarative and the calls are unit-testable against a mocked
// client. Shapes follow the OpenAPI (see api/components.go). Components form a
// tree (parent_id), is placed at a location, and belongs to zero or more systems
// through membership.
// A component's shape comes from the product it is an instance of (product_id),
// whose contract declares the properties every instance exposes.
export type Component = {
  id: string;
  name: string;
  label?: string;
  // The LABEL's pen (#682/#683): true means the platform rendered this display
  // name from a label rule, false means an operator typed it. Read-only; the
  // console reads it through lib/entities so nothing branches on it by hand.
  label_generated?: boolean;
  location?: string;
  // location_id is the location's uuid, the stable handle the tree builder
  // keys and resolves on (#627: name uniqueness is scoped to placement, so
  // two components can now legally share a name and only the uuid tells them
  // apart).
  location_id?: string;
  location_label?: string;
  // True when the component is placed at a location the reader may not open:
  // location and location_label name it, and location_id is absent (#3869).
  location_withheld?: boolean;
  // True when it has no location of its own and is where the nearest component above
  // it with one is: above says where, and no field names that component (#4029).
  location_inherited?: boolean;
  parent?: string;
  parent_id?: string;
  parent_label?: string;
  // The name of the component's primary system, its default when no system is
  // named, and how many it belongs to in total. Derived from membership: a
  // component can be in several, so there is no single pointer to read.
  // system_id is absent where the reader may not open the system.
  system?: string;
  system_id?: string;
  system_label?: string;
  system_count: number;
  // True when the component is, or was, the service in an observation
  // relationship, so its page asks what it reported on others (#3739). Optional
  // so a row built without it reads as a component that did not.
  reports_on_others?: boolean;
  product_id?: string;
  // The product's name, the display handle beside the uuid product_id.
  product?: string;
  // Whether the platform picked this name (a server-side generator) rather
  // than an operator typing it.
  name_generated?: boolean;
  // path/path_segments/renders (#627 Task 15): the dotted address and its two
  // display-only compact forms, set on a GET or LIST response (empty on a
  // create/update/move/rename/resetName response; a subsequent list refetch
  // fills it).
  path?: string;
  path_segments?: string[];
  renders?: { dash: string; bare: string };
  actions?: string[];
  effective_tags?: Record<string, string>;
};

export const componentsQuery = query(listComponents, "components");

// COMPONENTS_PAGE is the most rows the API returns for one read of /components
// (#2942); a fleet larger than it is read a page at a time.
export const COMPONENTS_PAGE = 1000;

// listComponents reads every component the caller may see, a page at a time: the
// API caps one read, and the console's pickers and outline need the whole set.
// A page token names the last row read, so a row created or removed between two
// pages cannot repeat or skip one; if the token itself goes stale (its row was
// removed) the read starts over, a few times at most.
export async function listComponents(): Promise<Component[]> {
  for (let attempt = 0; ; attempt++) {
    const all: Component[] = [];
    let token: string | undefined;
    for (;;) {
      const { data, error, response } = await api.GET("/components", { params: { query: { limit: COMPONENTS_PAGE, page_token: token } } });
      if (error) {
        if (attempt < 2 && token && response?.status === 400) break;
        throw error;
      }
      all.push(...((data?.components ?? []) as Component[]));
      token = data?.next_page_token;
      if (!token) return all;
    }
  }
}

// componentRef is a component as an address (a URL, an API filter) names it: its
// name when no other component the reader sees has it, and otherwise its uuid,
// since the server refuses a name two of them share. It is the uuid too until the
// components are read.
export function componentRef(components: Component[] | undefined, id: string): string {
  const name = components?.find((c) => c.id === id)?.name;
  return name && components!.filter((c) => c.name === name).length === 1 ? name : id;
}

export type CreateComponent = {
  // Optional (#627 Task 14): omit it and the platform mints "<stem>-<n>" from
  // the classified product's component_type. The console create form still
  // always sends one today (a later task optionalises the field itself); this
  // type just follows the API contract, which the CLI and a direct API caller
  // can already leave blank.
  name?: string;
  label?: string;
  parent?: string;
  system?: string;
  location?: string;
  product?: string;
  // The create form's name precondition (#702, and its review): the NAME the
  // form previewed and locked its name field on. Omitted unless the platform is
  // naming the row. It asserts what the row will be called and never sets it, so
  // the row stays name_generated; the name carries the stem, the suppression and
  // the number, so a type edited under the open form invalidates the claim where
  // the ordinal alone would not. A create that would land a different name is
  // refused with a 409 the form recovers from by re-reading the draft.
  expected_name?: string;
};

export async function createComponent(body: CreateComponent): Promise<Component> {
  const { data, error } = await api.POST("/components", { body });
  if (error) throw error;
  return data as Component;
}

export type UpdateComponent = {
  label?: string;
  // Reclassify to another product. The simulated component drawer changes among
  // its profile's variants this way (#890); empty is refused by the API.
  product?: string;
};

export async function updateComponent(name: string, body: UpdateComponent): Promise<Component> {
  const { data, error } = await api.PATCH("/components/{name}", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Component;
}

// A rename is its own call, not a field on the patch body. The API gates it with
// `<resource>:rename` rather than `<resource>:update`, because moving a name breaks
// stored references and is worth being able to withhold on its own.
export async function renameComponent(name: string, to: string): Promise<Component> {
  const { data, error } = await api.POST("/components/{name}:rename", { params: { path: { name } }, body: { name: to } });
  if (error) throw error;
  return data as Component;
}

// resetComponentName hands the pen back to the platform (#627 Task 15):
// regenerates the name from the component's current type and placement and
// marks name_generated, whether or not it already was. Gated by
// component:rename, the same token :rename uses.
export async function resetComponentName(name: string): Promise<Component> {
  const { data, error } = await api.POST("/components/{name}:resetName", { params: { path: { name } } });
  if (error) throw error;
  return data as Component;
}

// A move is its own call, not a field on the patch body (#1804): the API gates
// it with `component:move` rather than `component:update`, because a placement change
// is an authorization act. Both fields are three-state: omitted is unchanged,
// "" clears, a name (or uuid) sets. `parent` re-parents inside the component tree
// and is cycle-guarded by the server; `location` relocates. At least one is
// required (the server 422s neither).
export type MoveComponent = { location?: string; parent?: string };

export async function moveComponent(name: string, body: MoveComponent): Promise<Component> {
  const { data, error } = await api.POST("/components/{name}:move", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Component;
}

export type { NameCheck } from "./namecheck";

// checkComponentRename checks a typed name the way the rename would take it:
// the rename itself with validate_only, which writes nothing (#3008,
// namecheck.ts).
export async function checkComponentRename(name: string, to: string): Promise<NameCheck> {
  const { error } = await api.POST("/components/{name}:rename", { params: { path: { name } }, body: { name: to, validate_only: true } });
  return nameCheckOf(error, to);
}

// previewDeleteComponent is how many components and systems lose history when
// this one is deleted (#3820): a count, naming none.
export async function previewDeleteComponent(name: string): Promise<HistoryLost> {
  const { data, error } = await api.GET("/components/{name}:previewDelete", { params: { path: { name } } });
  if (error) throw error;
  return data!;
}

export async function deleteComponent(name: string): Promise<void> {
  const { error } = await api.DELETE("/components/{name}", { params: { path: { name } } });
  if (error) throw error;
}
