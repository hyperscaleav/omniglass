import { api } from "../api/client";
import type { CatalogIdRef } from "./catalog_key";
import { pickInheritedFacts, type InheritedFacts } from "./catalog";
import { query } from "@solidjs/router";

// The system_type catalog data layer: the taxonomy of what a system is
// for (ADR-0096, ADR-2034): meeting, teaching, signage. It is
// the system-side counterpart of component_type and it is NOT the standard: the
// type says what this system is for, the standard says which contract it is
// built to, and one fleet can hold ten signage standards under one
// type. It nests by parent_id/parent name (av over collaboration over board), and each
// identity fact (stem, abbrev, icon) inherits down the tree, overridable at any
// node: empty on a child means "inherit the nearest ancestor's".

export type SystemType = {
  // The namespace the row lives in (ADR-0318): builtin shipped, local the operator's.
  namespace: string;
  id: string;
  name: string;
  label: string;
  official: boolean;
  // The parent's name (for display) and id (the canonical handle); both absent
  // for a root type.
  parent?: string;
  parent_id?: string;
  // The prefix a generated system name is built from; empty inherits.
  stem?: string;
  // A glyph key resolved by components/icons.tsx; empty inherits.
  icon?: string;
  // The glyph this type SHOWS, resolved by the server over the whole chain
  // (#695): this row's icon when it has one, else the nearest ancestor's.
  resolved_icon?: string;
  // The compact form a label render uses (br, cls, vw); empty inherits.
  abbrev?: string;
} & InheritedFacts;

export const systemTypesQuery = query(listSystemTypes, "system_types");

function toSystemType(t: {
  namespace: string; id: string; name: string; label: string; official: boolean;
  parent?: string; parent_id?: string; stem?: string; icon?: string; resolved_icon?: string; abbrev?: string;
} & InheritedFacts): SystemType {
  return {
    namespace: t.namespace,
    id: t.id,
    name: t.name,
    label: t.label,
    official: t.official,
    parent: t.parent,
    parent_id: t.parent_id,
    stem: t.stem,
    icon: t.icon,
    resolved_icon: t.resolved_icon,
    abbrev: t.abbrev,
    // Served on the LISTING only, which is also the blade's read
    // (useSystemTypeRow finds its row in this query rather than fetching one),
    // so the blade pays nothing for them (#716).
    ...pickInheritedFacts(t),
  };
}

export async function listSystemTypes(): Promise<SystemType[]> {
  const { data, error } = await api.GET("/system-types");
  if (error) throw error;
  return (data?.system_types ?? []).map(toSystemType);
}

export type CreateSystemType = {
  name: string;
  label: string;
  // The parent system_type, by name or uuid; omit for a root type (which then
  // needs a stem of its own: there is no ancestor to inherit one from).
  parent_id?: string;
  stem?: string;
  icon?: string;
  abbrev?: string;
};

export async function createSystemType(body: CreateSystemType): Promise<SystemType> {
  const { data, error } = await api.POST("/system-types", { body });
  if (error) throw error;
  return toSystemType(data!);
}

// No parent_id: the gateway has no reparent leg (a correct one needs a cycle
// guard analogous to location's), so a custom type's placement in the tree is
// fixed at create, exactly as component_type's is.
export type UpdateSystemType = {
  label?: string;
  stem?: string;
  icon?: string;
  abbrev?: string;
};

export async function updateSystemType(ref: CatalogIdRef, body: UpdateSystemType): Promise<void> {
  const { error } = await api.PATCH("/system-types/{namespace}/{id}", { params: { path: { namespace: ref.namespace, id: ref.id } }, body });
  if (error) throw error;
}

export async function deleteSystemType(ref: CatalogIdRef): Promise<void> {
  const { error } = await api.DELETE("/system-types/{namespace}/{id}", { params: { path: { namespace: ref.namespace, id: ref.id } } });
  if (error) throw error;
}


export type SystemTypeNode = SystemType & { children: SystemTypeNode[]; depth: number };

// systemTypeTree groups the flat catalog into a forest by parent_id, for the admin
// page's rows and the classification picker's indented option list. It does
// not sort: the catalog is served in label order (#757), and grouping keeps
// the order each level was received in.
export function systemTypeTree(types: SystemType[]): SystemTypeNode[] {
  const byId = new Map<string, SystemTypeNode>(types.map((t) => [t.id, { ...t, children: [], depth: 0 }] as const));
  const roots: SystemTypeNode[] = [];
  for (const t of types) {
    const node = byId.get(t.id)!;
    const parent = t.parent_id ? byId.get(t.parent_id) : undefined;
    if (parent) parent.children.push(node);
    else roots.push(node);
  }
  const setDepth = (nodes: SystemTypeNode[], depth: number) => {
    for (const n of nodes) {
      n.depth = depth;
      setDepth(n.children, depth + 1);
    }
  };
  setDepth(roots, 0);
  return roots;
}

// flattenSystemTypeTree walks the tree depth-first (a parent immediately
// followed by its children) into the flat, indent-ordered row list the admin
// page and the classification picker both render from.
export function flattenSystemTypeTree(roots: SystemTypeNode[]): SystemTypeNode[] {
  const out: SystemTypeNode[] = [];
  const walk = (nodes: SystemTypeNode[]) => {
    for (const n of nodes) {
      out.push(n);
      walk(n.children);
    }
  };
  walk(roots);
  return out;
}
