import type { Component } from "./components";
import type { FleetView } from "./fleet";
import { componentPath, pathText, systemPath, type PathStep } from "./location_path";

// Where a related thing is, as a Relationships row says it under the name (#4412): the
// nearest location only, and only where it is not where this page's own component or
// system is. path is the whole trail, for the tip.
export type Nearest = { name: string; path: string };

// A location the reader may not open has no id, so it is compared by the words of its
// whole path.
const same = (a: PathStep[], b: PathStep[]): boolean => {
  const [x, y] = [a.at(-1), b.at(-1)];
  if (!x || !y) return false;
  return x.id && y.id ? x.id === y.id : pathText(a) === pathText(b);
};

// alike is the name a row adds when another thing reads the same, label and path. A thing
// named for its location says it once, by its name.
export function nearestOf(at: PathStep[], here: PathStep[], label: string, alike = ""): Nearest | undefined {
  const near = same(at, here) ? "" : (at.at(-1)?.label ?? "");
  const name = near === label ? "" : near;
  if (!name) return alike ? { name: alike, path: alike } : undefined;
  if (!alike) return { name, path: pathText(at) };
  return { name: `${name} (${alike})`, path: `${pathText(at)} (${alike})` };
}

// from is what the thing is read against in place of the page: the system a row is folded under.
export type NearestFinder = (thing: { kind: string; id: string }, label: string, alike?: string, from?: { kind: string; id: string }) => Nearest | undefined;

// nearestFinder reads where each related thing is against where the page's own is. It says
// nothing until both reads have answered, so no location shows and then goes.
export function nearestFinder(view: FleetView | undefined, components: ReadonlyMap<string, Component> | undefined, page: { kind: string; id: string }): NearestFinder {
  if (!view || !components) return () => undefined;
  const pathOfThing = (t: { kind: string; id: string }) =>
    t.kind === "system" ? systemPath(view, t.id) : componentPath(view, components.get(t.id), components.get(t.id)?.system_id);
  const here = pathOfThing(page);
  return (thing, label, alike, from) => (thing.id ? nearestOf(pathOfThing(thing), from ? pathOfThing(from) : here, label, alike) : undefined);
}
