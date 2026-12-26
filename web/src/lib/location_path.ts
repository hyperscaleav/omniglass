import type { FleetAboveBody } from "../api/api.gen";
import type { Crumb } from "./breadcrumb";
import { systemsAtLocation } from "./detail";
import { entityLabel } from "./entities";
import { locationIndex, type FleetView } from "./fleet";

// Where a thing is, as one run of locations from the top of the tree down to the
// one it sits at (#4029, ADR-3888). Every page that says where a thing is draws
// this run: the top bar's path, the Location card, a side panel and a list row.
//
// A location the reader may open carries its id, and links. One they may not is
// the name the server sent and nothing else, so there is nothing here to link to
// it, colour it or count it by.
export type PathStep = { id?: string; label: string };

// What a row says of where it is: the id of a location the reader may open, or
// the locations above as the server names them, outermost first.
type Located = { location?: string | null; above?: FleetAboveBody[] | null };

const named = (l: FleetAboveBody): PathStep => (l.id ? { id: l.id, label: entityLabel(l) } : { label: entityLabel(l) });

export function pathOf(view: FleetView | undefined, at: Located): PathStep[] {
  const index = view ? locationIndex(view) : new Map<string, never>();
  const seen = new Set<string>();
  // A run the server sent starts at the top, or at a location the reader may
  // open: that one's own run goes in front of it.
  const run = (above: FleetAboveBody[]): PathStep[] => {
    const first = above[0]?.id ? tree(above[0].id) : [];
    return first.length > 0 ? [...first, ...above.slice(1).map(named)] : above.map(named);
  };
  // The locations in the view down to id, then whatever is above the highest.
  const tree = (id: string): PathStep[] => {
    const out: PathStep[] = [];
    let l = index.get(id);
    while (l && !seen.has(l.id)) {
      seen.add(l.id);
      out.unshift({ id: l.id, label: entityLabel(l) });
      if (l.above?.length) return [...run(l.above), ...out];
      l = l.parent ? index.get(l.parent) : undefined;
    }
    return out;
  };
  if (at.above?.length) return run(at.above);
  return at.location ? tree(at.location) : [];
}

const systemOf = (view: FleetView | undefined, id: string | null | undefined) => (id ? (view?.systems ?? []).find((s) => s.id === id) : undefined);

export function systemPath(view: FleetView | undefined, systemId: string | null | undefined): PathStep[] {
  return pathOf(view, systemOf(view, systemId) ?? {});
}

// A system's path in the top bar. A system alone at its location carries that
// location in its title, so the path ends at the parent. A location shared by
// several has a view of its own, and one the reader may not open is in no title,
// so the path keeps both.
export function systemTrail(view: FleetView, systemId: string): PathStep[] {
  const at = systemOf(view, systemId)?.location;
  const steps = systemPath(view, systemId);
  return at && systemsAtLocation(view, at).length === 1 ? steps.slice(0, -1) : steps;
}

type LocatedComponent = { location_id?: string | null; location?: string | null; location_label?: string; location_withheld?: boolean; location_inherited?: boolean; above?: FleetAboveBody[] | null };

// A component's path: its own location, or the one the server says it inherits
// from the component it sits in, or its primary system's standing in for one it
// does not have. A location of its own that the reader may not open is still its
// own, and nothing stands in for it (#3869).
export function componentPath(view: FleetView | undefined, c: LocatedComponent | undefined, primarySystemId: string | null | undefined): PathStep[] {
  if (!c) return [];
  if (c.above?.length) return pathOf(view, { above: c.above });
  if (!c.location_withheld) return c.location_id ? pathOf(view, { location: c.location_id }) : systemPath(view, primarySystemId);
  return c.location ? [{ label: entityLabel({ name: c.location, label: c.location_label }) }] : [];
}

export const pathText = (steps: PathStep[]): string => steps.map((p) => p.label).join(" / ");

export const stepHref = (p: PathStep): string | undefined => (p.id ? `/locations/${p.id}` : undefined);

// The run as the top bar's crumbs. One with no id is keyed by where it stands,
// since two may share a name.
export const pathCrumbs = (steps: PathStep[]): Crumb[] => steps.map((p, i) => ({ key: p.id ?? `above-${i}`, label: p.label, href: stepHref(p) }));
