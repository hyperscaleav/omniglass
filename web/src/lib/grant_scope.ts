import { createMemo } from "solid-js";
import { useRead } from "./read";
import { can, useMe } from "./auth";
import { locationsQuery, type Location } from "./locations";
import { locationTypesQuery } from "./location_types";
import { systemsQuery, type System } from "./systems";
import { componentsQuery, type Component } from "./components";
import { locationTreeNodes } from "./location_tree";
import type { TypeShape } from "./location_type_graph";
import { entityLabel } from "./entities";
import { pathTo, type TreeNode } from "./treeselect";

// What a grant can be made on, for the two places one is made (a person and a
// user group, #4443). Each kind nests by parent_id, as the other pickers do.
// parent is a name, so it can never be matched against an id.

export type ScopeKindTree = "location" | "system" | "component";

export interface ScopeRows {
  locations: Location[];
  types: TypeShape[];
  systems: System[];
  components: Component[];
}

export interface ScopeNode extends TreeNode {
  // The name, which a search matches as well as the label.
  alias: string;
  // What it is inside, shown in search results.
  under: string;
  // What sets it apart from others with the same label; empty when the label is enough.
  tell: string;
  // The words for a chip: the label, plus tell when there is one.
  full: string;
}

type PlacedRow = Pick<System, "id" | "name" | "label" | "parent" | "parent_id" | "parent_label" | "location" | "location_id" | "location_label">;

interface Draft {
  node: TreeNode;
  name: string;
  // The parent's words when the parent is not in the list.
  unlisted: string;
  // Where a system or a component is placed.
  place: string;
}

export function scopeNodes(kind: ScopeKindTree, rows: ScopeRows): ScopeNode[] {
  const places = locationTreeNodes(rows.locations, rows.types);
  let drafts: Draft[];
  if (kind === "location") {
    drafts = places.map((node, i) => ({ node, name: rows.locations[i].name, unlisted: "", place: "" }));
  } else {
    const list: PlacedRow[] = kind === "system" ? rows.systems : rows.components;
    const listed = new Set(list.map((r) => r.id));
    drafts = list.map((r) => ({
      node: { id: r.id, value: r.id, label: entityLabel(r), parentId: r.parent_id },
      name: r.name,
      unlisted: r.parent_id && listed.has(r.parent_id) ? "" : (r.parent_label || r.parent) ?? "",
      place: (r.location_id && pathTo(places, r.location_id).join(" / ")) || r.location_label || r.location || "",
    }));
  }

  const tree = drafts.map((d) => d.node);
  const sameLabel = new Map<string, { id: string; says: string[] }[]>();
  const out = drafts.map((d) => {
    const under = pathTo(tree, d.node.id).slice(0, -1).join(" / ") || d.unlisted;
    // The ways to tell it apart, best first. The name comes last.
    const says = [under, d.place, under && d.place ? `${under}, at ${d.place}` : "", d.name];
    const group = sameLabel.get(d.node.label) ?? [];
    group.push({ id: d.node.id, says });
    sameLabel.set(d.node.label, group);
    return { d, under, says };
  });

  return out.map(({ d, under, says }) => {
    const label = d.node.label;
    const others = sameLabel.get(label)!.filter((o) => o.id !== d.node.id);
    let at = -1;
    if (others.length) {
      at = says.findIndex((s, i) => s !== "" && others.every((o) => o.says[i] !== s));
      if (at < 0) at = says.length - 1;
    }
    const tell = at < 0 ? "" : says[at];
    const full = !tell ? label : at === says.length - 1 ? `${label} (${tell})` : `${tell} / ${label}`;
    return { ...d.node, alias: d.name, under, tell, full };
  });
}

// useGrantScopes reads the three lists and hands GrantBuilder what it asks for.
export function useGrantScopes(needed: () => boolean) {
  const me = useMe();
  const locations = useRead(locationsQuery, () => needed() && ([] as const));
  // Types only order siblings, and have their own permission.
  const types = useRead(locationTypesQuery, () => needed() && can(me.data, "location_type", "read") && ([] as const));
  const systems = useRead(systemsQuery, () => needed() && ([] as const));
  const components = useRead(componentsQuery, () => needed() && ([] as const));
  const rows = (): ScopeRows => ({
    locations: locations.data ?? [],
    types: types.data ?? [],
    systems: systems.data ?? [],
    components: components.data ?? [],
  });
  const trees = createMemo(() => {
    const r = rows();
    return { location: scopeNodes("location", r), system: scopeNodes("system", r), component: scopeNodes("component", r) };
  });
  const names = createMemo(() => new Map(Object.values(trees()).flat().map((n) => [n.id, n.full])));
  return {
    entities: (kind: ScopeKindTree): ScopeNode[] => trees()[kind],
    scopeName: (id: string): string | undefined => names().get(id),
  };
}
