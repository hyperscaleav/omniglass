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

// The paths of the things with one label, worked out once however many rows ask: each
// whole path, and how many of them end each way.
export type Namesakes = { whole: ReadonlySet<string>; ends: ReadonlyMap<string, number> };

export function namesakesOf(paths: PathStep[][]): Namesakes {
  const whole = new Set<string>();
  const ends = new Map<string, number>();
  for (const p of paths) {
    const text = pathText(p);
    if (!p.length || whole.has(text)) continue;
    whole.add(text);
    for (let n = 1; n <= p.length; n++) {
      const end = pathText(p.slice(-n));
      ends.set(end, (ends.get(end) ?? 0) + 1);
    }
  }
  return { whole, ends };
}

// alike is the name a row adds when another thing reads the same, label and path. A thing
// named for its location says it once, by its name, unless a namesake is somewhere else,
// and then it says the shortest end of its path that no namesake elsewhere also has.
export function nearestOf(at: PathStep[], here: PathStep[], label: string, alike = "", namesakes?: Namesakes): Nearest | undefined {
  // Its own path may be among them, and is no rival.
  const own = namesakes?.whole.has(pathText(at)) ? 1 : 0;
  const rivals = (namesakes?.whole.size ?? 0) > own;
  let near = "";
  if (!same(at, here) && at.length) {
    let n = 1;
    near = pathText(at.slice(-n));
    while (rivals && n < at.length && (namesakes!.ends.get(near) ?? 0) > own) near = pathText(at.slice(-++n));
  }
  const name = near === label && !rivals ? "" : near;
  if (!name) return alike ? { name: alike, path: alike } : undefined;
  if (!alike) return { name, path: pathText(at) };
  return { name: `${name} (${alike})`, path: `${pathText(at)} (${alike})` };
}

// from is what the thing is read against in place of the page: the system a row is folded under.
export type NearestFinder = (thing: { kind: string; id: string }, label: string, alike?: string, from?: { kind: string; id: string }) => Nearest | undefined;

// nearestFinder reads where each related thing is against where the page's own is, and
// against the others listed with the same label. It says
// nothing until both reads have answered, so no location shows and then goes.
export function nearestFinder(view: FleetView | undefined, components: ReadonlyMap<string, Component> | undefined, page: { kind: string; id: string }, listed: { kind: string; id: string; label: string }[] = []): NearestFinder {
  if (!view || !components) return () => undefined;
  const pathOfThing = (t: { kind: string; id: string }) =>
    t.kind === "system" ? systemPath(view, t.id) : componentPath(view, components.get(t.id), components.get(t.id)?.system_id);
  const here = pathOfThing(page);
  const paths = new Map<string, PathStep[][]>();
  for (const t of listed) {
    const found = paths.get(t.label);
    if (found) found.push(pathOfThing(t));
    else paths.set(t.label, [pathOfThing(t)]);
  }
  const byLabel = new Map([...paths].map(([label, list]) => [label, namesakesOf(list)]));
  return (thing, label, alike, from) => {
    if (!thing.id) return undefined;
    return nearestOf(pathOfThing(thing), from ? pathOfThing(from) : here, label, alike, byLabel.get(label));
  };
}
