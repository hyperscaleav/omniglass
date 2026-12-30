import { type FleetView } from "./fleet";
import { healthOf, type HealthState } from "./health";
import { entityLabel } from "./entities";
import { systemAddress } from "./system_name";

// The outline's model (#866): every location in the fleet as one tree, each
// location wearing the system that sits there.
//
// Operators think of a room AS its system: the location is the location in the
// tree, and the system is what the location is (its standard, its health), not a
// second node beneath it. So the tree holds locations only. A location holding one
// system wears it on its own row and lists that system's components directly
// beneath; a location holding several groups its components under one header per
// system. Location types are customer data (ADR-0102), so nothing here reads a
// type's name: the tree comes from parent links, counts come from the
// catalog's own labels, and folding comes from the tree's shape.
//
// Pure, so everything an operator could dispute (where a component lands, what
// a count says, what folds) is unit-tested without a DOM.

export type Lights = { healthy: number; degraded: number; outage: number };

// address is the label of the location the system sits at when it says more
// than the system's own label does (lib/system_name.ts, #2757); the location's
// row reads it, so the system it wears brings its name beside it.
export type SystemRef = { id: string; name: string; label: string; address?: string; standard: string; health: HealthState | null };

export type ComponentRow = {
  id: string;
  name: string;
  label: string;
  product: string;
  // The component type's icon key (resolved by components/icons.tsx).
  icon: string;
  health: HealthState | null;
  // The other systems a shared component serves, by label.
  also: string[];
  // The systems of a component listed where it is placed, none of which is
  // there, by label (#4115). A name and no more: one of them may be a system
  // the reader may not open.
  inSystems?: string[];
};

// knownEmpty marks a system that has no components, as opposed to none the
// reader may see (#4031).
export type ComponentGroup = { system: SystemRef | null; components: ComponentRow[]; knownEmpty?: boolean };

export type LocationNode = {
  // The deepest location in a folded chain: what selection, expansion and the
  // side panel act on.
  id: string;
  // The locations this row stands for, top first: one, or a folded chain.
  // name is the location's reference, what omnibot is handed (#2122).
  chain: { id: string; name: string; label: string; typeName: string }[];
  type: string;
  typeName: string;
  icon: string;
  systems: SystemRef[];
  groups: ComponentGroup[];
  children: LocationNode[];
  contents: string;
  lights: Lights;
  // The one system's health when the location holds exactly one; otherwise the
  // row's lights carry it.
  health: HealthState | null;
  // A place the reader may not open (ADR-3888): its name, drawn as plain text,
  // over what they can open beneath it. It has no uuid, so its id is its path of
  // names (placeKey), which addresses nothing; its lights are only for the rows
  // above it to add up, never for its own.
  plain?: boolean;
};

// Whether a row stands for a location the reader can open. The other two are a
// place they may not open and the "Not placed" group: neither opens, takes an
// add, or wears a system, so each lists its systems as rows of their own.
export const isOpenable = (n: Pick<LocationNode, "id" | "plain">) => n.id !== "unplaced" && !n.plain;

// The one system a location wears on its own row, if it wears one.
export const wornSystem = (n: Pick<LocationNode, "id" | "plain" | "systems">): SystemRef | undefined =>
  isOpenable(n) && n.systems.length === 1 ? n.systems[0] : undefined;

export type Outline = {
  roots: LocationNode[];
  unplaced: LocationNode | null;
  systemCount: number;
  tags: Map<string, Record<string, string>>;
};

type TypeInfo = { name: string; label: string; icon: string };

export type OutlineInput = {
  view: FleetView;
  components: Array<{ id: string; name: string; label?: string; product?: string; system_id?: string; system?: string; system_label?: string; system_count?: number; location_id?: string; location?: string; location_label?: string }>;
  systems: Array<{ id: string; standard?: string; system_type?: string }>;
  types: TypeInfo[];
  // Whether the reader may read every component. The fleet view lists only the
  // ones they may read, so without this a system with none listed is not known
  // to be empty (#4031).
  seesEveryComponent: boolean;
  // Whether the reader may read every location, system and component. Without
  // that, a location with nothing listed is not known to be Empty (#4087).
  seesWholeFleet: boolean;
  // The same for locations and systems, so each count waits only on what it counts.
  seesEveryLocation: boolean;
  seesEverySystem: boolean;
  standardLabel: (handle: string) => string;
  productLabel: (handle: string) => string;
  // Effective tags by location, system or component id, for the tag filter.
  tags?: Map<string, Record<string, string>>;
  // A component's icon key from its product handle (product to component
  // type to that type's resolved icon).
  componentIcon?: (product: string) => string;
};

const emptyLights = (): Lights => ({ healthy: 0, degraded: 0, outage: 0 });

function addLights(into: Lights, from: Lights): void {
  into.healthy += from.healthy;
  into.degraded += from.degraded;
  into.outage += from.outage;
}

const byLabel = <T extends { label: string; id: string }>(a: T, b: T) => a.label.localeCompare(b.label) || a.id.localeCompare(b.id);

// A type label in a count reads as the word does in a sentence ("3 rooms"),
// except an acronym, which keeps its capitals ("2 HVAC Zones").
export function countWord(label: string, n: number): string {
  const word = /^[A-Z][a-z]/.test(label) ? label[0].toLowerCase() + label.slice(1) : label;
  if (n === 1) return `${n} ${word}`;
  if (/(s|x|z|ch|sh)$/i.test(word)) return `${n} ${word}es`;
  if (/[^aeiou]y$/i.test(word)) return `${n} ${word.slice(0, -1)}ies`;
  return `${n} ${word}s`;
}

// What a system with nothing in its slots reads as: it is a place, not an
// empty one (#2464).
export const NO_COMPONENTS = "no components yet";

// PLATFORM_SYSTEM_TYPE is the reserved system type of the one system that holds
// Omniglass's own parts (its servers' and outposts' components). It is placed
// nowhere by design and the platform refuses to move it, so it is not a place
// for Explore to ask an operator to fill (#2989); its own page is Platform.
export const PLATFORM_SYSTEM_TYPE = "platform";

// withoutPlatform drops the platform system from the fleet view's systems, so
// every count of "systems" (Explore's header, Home's tile) is the same set.
export function withoutPlatform<T extends { id: string }>(fleetSystems: T[], systems: { id: string; system_type?: string }[]): T[] {
  const platformIds = new Set(systems.filter((s) => s.system_type === PLATFORM_SYSTEM_TYPE).map((s) => s.id));
  return fleetSystems.filter((s) => !platformIds.has(s.id));
}

type Above = NonNullable<NonNullable<FleetView["locations"]>[number]["above"]>[number];
// A place in the tree: a location the reader can open, or one they are only
// told the name of.
type Place = { id: string; name: string; label: string; location_type: string; parent?: string; plain?: boolean };

// placeKey is what a place with no uuid goes by here: its name under its
// parent's own key. A name is unique under its parent, so two places with one
// label under different parents stay two, and the same place named by two rows
// is one.
const placeKey = (parent: string | undefined, name: string) => `plain:${parent ?? ""}/${name}`;

export function buildOutline(input: OutlineInput): Outline {
  const locations: Place[] = (input.view.locations ?? []).map((l) => ({ ...l }));
  const fleetSystems = withoutPlatform(input.view.systems ?? [], input.systems);
  const typeOf = new Map(input.types.map((t) => [t.name, t] as const));
  const standardOf = new Map(input.systems.map((s) => [s.id, s.standard ?? ""] as const));
  const componentOf = new Map(input.components.map((c) => [c.id, c] as const));
  const locationIds = new Set(locations.map((l) => l.id));
  const locationById = new Map(locations.map((l) => [l.id, l] as const));
  // The places above a row, as the fleet view names them, added to the tree; the
  // answer is the one the row sits at.
  const placed = (above: Above[] | null | undefined): string | undefined => {
    let at: string | undefined;
    for (const a of above ?? []) {
      const parent: string | undefined = at;
      at = a.id ?? placeKey(parent, a.name);
      if (locationIds.has(at)) continue;
      locationIds.add(at);
      locations.push({ id: at, name: a.name, label: a.label ?? "", location_type: "", parent, plain: true });
    }
    return at;
  };
  for (const l of input.view.locations ?? []) if (l.above?.length) locationById.get(l.id)!.parent = placed(l.above);
  const looseComponent = new Map((input.view.components ?? []).map((c) => [c.component, c] as const));
  const iconFor = (product: string | undefined) => (product && input.componentIcon ? input.componentIcon(product) : "box");

  const systemRef = (s: (typeof fleetSystems)[number]): SystemRef => {
    const std = standardOf.get(s.id);
    return { id: s.id, name: s.name, label: entityLabel(s), address: systemAddress(s, s.location ? locationById.get(s.location) : undefined), standard: std ? input.standardLabel(std) : "", health: healthOf(s.health) };
  };

  // Which systems each component serves, so a shared one can name the others.
  const servedBy = new Map<string, string[]>();
  for (const s of fleetSystems) for (const d of s.dots ?? []) {
    const list = servedBy.get(d.component) ?? [];
    list.push(entityLabel(s));
    servedBy.set(d.component, list);
  }

  const componentRows = (s: (typeof fleetSystems)[number]): ComponentRow[] =>
    (s.dots ?? [])
      .map((d) => {
        const c = componentOf.get(d.component);
        const label = c ? entityLabel({ name: c.name, label: c.label }) : d.name;
        return {
          id: d.component,
          name: c?.name ?? d.name,
          label,
          product: c?.product ? input.productLabel(c.product) : "",
          icon: iconFor(c?.product),
          health: healthOf(d.health),
          also: (servedBy.get(d.component) ?? []).filter((l) => l !== entityLabel(s)),
        };
      })
      .sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));

  const systemsAt = new Map<string, (typeof fleetSystems)[number][]>();
  const placeOf = new Map<string, string>();
  const unplacedSystems: (typeof fleetSystems)[number][] = [];
  for (const s of fleetSystems) {
    const at = s.location ?? placed(s.above);
    if (at && locationIds.has(at)) {
      placeOf.set(s.id, at);
      const list = systemsAt.get(at) ?? [];
      list.push(s);
      systemsAt.set(at, list);
    } else {
      unplacedSystems.push(s);
    }
  }

  // The systems that list each component, the platform's included.
  const viewSystems = input.view.systems ?? [];
  const holdersOf = new Map<string, { id: string; label: string; health: HealthState | null }[]>();
  for (const s of viewSystems) for (const d of s.dots ?? []) {
    const list = holdersOf.get(d.component) ?? [];
    list.push({ id: s.id, label: entityLabel(s), health: healthOf(d.health) });
    holdersOf.set(d.component, list);
  }

  // Components under the location they sit at, where no system there lists them:
  // one in no system the reader sees, and one placed here whose system is
  // somewhere else, which names it (#4115). One in no system with no location
  // joins the "Not placed" group, so a component created a moment ago without a
  // placement is never invisible.
  const looseAt = new Map<string, ComponentRow[]>();
  const looseNowhere: ComponentRow[] = [];
  for (const c of input.components) {
    const holders = holdersOf.get(c.id) ?? [];
    // The component's own row names its primary system even to a reader who may
    // not open it, who is told the name and nothing else (ADR-3888).
    const named = holders.map((h) => h.label);
    if (c.system && !holders.some((h) => h.id === c.system_id)) named.unshift(entityLabel({ name: c.system, label: c.system_label }));
    const row: ComponentRow = { id: c.id, name: c.name, label: entityLabel({ name: c.name, label: c.label }), product: c.product ? input.productLabel(c.product) : "", icon: iconFor(c.product), health: holders[0]?.health ?? null, also: [], inSystems: named.length > 0 ? named : undefined };
    let at: string | undefined;
    if (c.system_id || holders.length > 0) {
      // Only a location of its own: a system already says where the rest are.
      at = c.location_id;
      const ids = [...holders.map((h) => h.id), c.system_id ?? ""];
      if (!at || !locationIds.has(at) || ids.some((id) => placeOf.get(id) === at)) continue;
    } else {
      // The component's own row names its location where the reader may not open
      // it, so one the fleet view has not caught up with still reads as placed.
      // One with none of its own is where the fleet view says the one it sits in is.
      const seen = looseComponent.get(c.id);
      at = c.location_id ?? seen?.location ?? placed(seen?.above ?? (c.location ? [{ name: c.location, label: c.location_label }] : undefined));
      if (!at || !locationIds.has(at)) { looseNowhere.push(row); continue; }
    }
    const list = looseAt.get(at) ?? [];
    list.push(row);
    looseAt.set(at, list);
  }

  const childrenOf = new Map<string, typeof locations>();
  for (const l of locations) {
    if (!l.parent || !locationIds.has(l.parent)) continue;
    const list = childrenOf.get(l.parent) ?? [];
    list.push(l);
    childrenOf.set(l.parent, list);
  }

  const groupsFor = (systems: (typeof fleetSystems)[number][], loose: ComponentRow[]): ComponentGroup[] => {
    const groups: ComponentGroup[] = systems
      .map((s) => {
        const components = componentRows(s);
        return { system: systemRef(s), components, knownEmpty: input.seesEveryComponent && components.length === 0 };
      })
      .sort((a, b) => byLabel(a.system!, b.system!));
    if (loose.length > 0) groups.push({ system: null, components: [...loose].sort((a, b) => a.name.localeCompare(b.name)) });
    return groups;
  };

  const lightsOf = (systems: SystemRef[]): Lights => {
    const l = emptyLights();
    for (const s of systems) if (s.health) l[s.health]++;
    return l;
  };

  const visiting = new Set<string>();
  const build = (loc: (typeof locations)[number], chain: LocationNode["chain"]): LocationNode | null => {
    if (visiting.has(loc.id)) return null;
    visiting.add(loc.id);
    const here = (systemsAt.get(loc.id) ?? []).slice().sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)) || a.id.localeCompare(b.id));
    const loose = looseAt.get(loc.id) ?? [];
    const kids = (childrenOf.get(loc.id) ?? []).filter((k) => !visiting.has(k.id));
    const link = [...chain, { id: loc.id, name: loc.name, label: entityLabel(loc), typeName: loc.location_type }];

    // Fold: a location holding nothing of its own whose only child is another
    // location becomes one row with that child. A place the reader may not open
    // folds only into another such place: a row that opens is one that is open
    // all through.
    if (here.length === 0 && loose.length === 0 && kids.length === 1 && !kids[0].plain === !loc.plain) {
      const folded = build(kids[0], link);
      if (folded) {
        visiting.delete(loc.id);
        return folded;
      }
    }

    const children = kids
      .map((k) => build(k, []))
      .filter((n): n is LocationNode => n !== null)
      .sort((a, b) => a.chain[0].label.localeCompare(b.chain[0].label) || a.id.localeCompare(b.id));
    visiting.delete(loc.id);

    const systems = here.map(systemRef);
    const groups = groupsFor(here, loose);
    const lights = lightsOf(systems);
    for (const c of children) addLights(lights, c.lights);

    const componentCount = groups.reduce((n, g) => n + g.components.length, 0);
    // A count over only what the reader may read could be too low, so it is
    // left off for one who may not read it all (#4100).
    const counts = new Map<string, number>();
    // Counted by the place each child row starts at: a folded row is a chain,
    // and its parent holds the first place in it.
    for (const c of children) if (!c.plain) counts.set(c.chain[0].typeName, (counts.get(c.chain[0].typeName) ?? 0) + 1);
    const parts = input.seesEveryLocation ? [...counts.entries()].map(([t, n]) => countWord(entityLabel(typeOf.get(t) ?? { name: t }), n)) : [];
    // Several systems here is what a place holds, so Detail says so; one is
    // worn by the row (its standard and health) and needs no count.
    if (systems.length > 1 && input.seesEverySystem) parts.push(countWord("system", systems.length));
    if (input.seesEveryComponent && componentCount > 0) parts.push(countWord("component", componentCount));
    else if (input.seesEveryComponent && systems.length > 0) parts.push(NO_COMPONENTS);

    if (loc.plain) return { id: loc.id, chain: link, type: "", typeName: "", icon: "", systems, groups, children, contents: "", lights, health: null, plain: true };

    const info = typeOf.get(loc.location_type);
    return {
      id: loc.id,
      chain: link,
      type: entityLabel(info ?? { name: loc.location_type }),
      typeName: loc.location_type,
      icon: info?.icon ?? "",
      systems,
      groups,
      children,
      // One holding a system, or only a place the reader may not open, is not
      // empty, and what they cannot open is not counted.
      contents: parts.length > 0 ? parts.join(", ") : children.length > 0 || systems.length > 0 || !input.seesWholeFleet ? "" : "Empty",
      lights,
      health: systems.length === 1 ? systems[0].health : null,
    };
  };

  const roots = locations
    .filter((l) => !l.parent || !locationIds.has(l.parent))
    .map((l) => build(l, []))
    .filter((n): n is LocationNode => n !== null)
    .sort((a, b) => a.chain[0].label.localeCompare(b.chain[0].label) || a.id.localeCompare(b.id));

  let unplaced: LocationNode | null = null;
  if (unplacedSystems.length > 0 || looseNowhere.length > 0) {
    const systems = unplacedSystems.map(systemRef).sort(byLabel);
    const groups = groupsFor(unplacedSystems, looseNowhere);
    // The loose ones and the systems' own (#4136), a shared one once.
    const componentCount = new Set(groups.flatMap((g) => g.components.map((c) => c.id))).size;
    const parts = [
      ...(systems.length > 0 && input.seesEverySystem ? [countWord("system", systems.length)] : []),
      ...(!input.seesEveryComponent ? [] : componentCount > 0 ? [countWord("component", componentCount)] : systems.length > 0 ? [NO_COMPONENTS] : []),
    ];
    unplaced = {
      id: "unplaced",
      chain: [{ id: "unplaced", name: "", label: "Not placed", typeName: "" }],
      type: "",
      typeName: "",
      icon: "",
      systems,
      groups,
      children: [],
      contents: parts.join(", "),
      lights: lightsOf(systems),
      health: null,
    };
  }

  return { roots, unplaced, systemCount: fleetSystems.length, tags: input.tags ?? new Map() };
}

// One filterable row: a location or a component, with its path (the locations above
// it, top first) and the facts the filter bar matches on.
export type OutlineEntry = {
  // A "system" entry exists only for a system in a place holding several, in one
  // the reader may not open, or in the "Not placed" group: any other place
  // holding exactly one wears it, and is its row.
  kind: "location" | "system" | "component";
  id: string;
  label: string;
  // The name of the system a location wears, when its label is not the
  // location's own (#2757): the location is the address, this the name.
  name?: string;
  path: string[];
  // A component listed where it is placed and under a system elsewhere: the
  // other places, which the path filter matches too, and the systems it names.
  otherPaths?: string[][];
  inSystems?: string[];
  type: string;
  standard: string;
  product: string;
  health: HealthState | null;
  tags: Record<string, string>;
  search: string;
};

// The components a location lists outside any system there.
export const looseOf = (n: LocationNode | null | undefined): ComponentRow[] => n?.groups.find((g) => !g.system)?.components ?? [];

// own is the location the roots sit under, on its own page: the components it
// lists outside any system there are listed too (#4099, #4115).
export function entriesOf(outline: Outline, roots?: LocationNode[], own?: LocationNode | null): OutlineEntry[] {
  const out: OutlineEntry[] = [];
  // A component listed in several places in the tree is one row to filter and to
  // count. Where one of them is where it is placed, the row reads that one.
  const seen = new Map<string, OutlineEntry>();
  const addComponent = (c: ComponentRow, path: string[], standard: string) => {
    const had = seen.get(c.id);
    if (had) {
      if (c.inSystems) {
        had.otherPaths = [had.path];
        had.path = path;
        had.inSystems = c.inSystems;
        had.search = [had.search, ...c.inSystems].join(" ");
      } else if (had.inSystems) {
        had.otherPaths = [...(had.otherPaths ?? []), path];
        had.standard ||= standard;
      }
      return;
    }
    const entry: OutlineEntry = {
      kind: "component",
      id: c.id,
      label: c.label,
      path,
      inSystems: c.inSystems,
      type: "",
      standard,
      product: c.product,
      health: c.health,
      tags: outline.tags.get(c.id) ?? {},
      search: [c.label, c.name, c.product, ...(c.inSystems ?? [])].join(" "),
    };
    seen.set(c.id, entry);
    out.push(entry);
  };
  const visit = (n: LocationNode, above: string[]) => {
    const own = n.chain[n.chain.length - 1].label;
    const path = [...above, ...n.chain.slice(0, -1).map((c) => c.label)];
    // One system wears the location; several (or the ones under a row that does
    // not open) are rows of their own, each with its own verdict.
    const wears = wornSystem(n) !== undefined;
    // A place the reader may not open is nothing to find: it is the path of what
    // is beneath it, which the path filter still matches.
    if (!n.plain) out.push({
      kind: "location",
      id: n.id,
      label: own,
      name: wears && n.systems[0].address ? n.systems[0].label : undefined,
      path,
      type: n.type,
      standard: wears ? n.systems[0].standard : "",
      product: "",
      health: wears ? n.systems[0].health : null,
      // A location's tags are its own, merged over the ones its systems carry.
      tags: Object.assign({}, ...n.systems.map((s) => outline.tags.get(s.id) ?? {}), outline.tags.get(n.id) ?? {}),
      search: [own, ...(wears ? n.systems.flatMap((s) => [s.label, s.name, s.standard]) : [])].join(" "),
    });
    const below = [...path, own];
    for (const g of n.groups) {
      if (!wears && g.system) {
        out.push({
          kind: "system",
          id: g.system.id,
          label: g.system.label,
          path: below,
          type: "",
          standard: g.system.standard,
          product: "",
          health: g.system.health,
          tags: outline.tags.get(g.system.id) ?? {},
          search: [g.system.label, g.system.name, g.system.standard].join(" "),
        });
      }
      for (const c of g.components) addComponent(c, below, g.system?.standard ?? "");
    }
    for (const k of n.children) visit(k, below);
  };
  if (roots) {
    for (const r of roots) visit(r, []);
    for (const c of looseOf(own)) addComponent(c, [], "");
  } else {
    for (const r of outline.roots) visit(r, []);
    if (outline.unplaced) visit(outline.unplaced, []);
  }
  return out;
}

// One location's own node, unfolded (#872): what a location's detail view lists
// beneath its card. A fold may have swallowed the location into a chain
// ("Headquarters / West"); rooted at Headquarters, the rest of the chain is
// its one child, and rooted at West the row is West alone. Null when the
// outline holds no such location.
export function rootAt(outline: Outline, id: string): LocationNode | null {
  const find = (ns: LocationNode[]): LocationNode | null => {
    for (const n of ns) {
      const idx = n.chain.findIndex((c) => c.id === id);
      if (idx === n.chain.length - 1) return { ...n, chain: [n.chain[idx]] };
      if (idx >= 0) {
        const rest: LocationNode = { ...n, chain: n.chain.slice(idx + 1) };
        const own = n.chain[idx];
        return { ...n, id: own.id, chain: [own], systems: [], groups: [], health: null, children: [rest], contents: n.contents, lights: n.lights };
      }
      const hit = find(n.children);
      if (hit) return hit;
    }
    return null;
  };
  return find(outline.roots);
}

// The rows to expand, top first, so the row with this id shows: a location's
// ancestors, or a component's location and that location's ancestors.
export function ancestorsOf(outline: Outline, id: string): string[] {
  const walk = (n: LocationNode, above: string[]): string[] | null => {
    if (n.chain.some((c) => c.id === id)) return above;
    if (n.groups.some((g) => g.components.some((c) => c.id === id))) return [...above, n.id];
    // A system shows as its location's own row, unless the location heads a row per
    // system (it holds several, or the row does not open).
    if (n.groups.some((g) => g.system?.id === id)) return !isOpenable(n) || n.systems.length > 1 ? [...above, n.id] : above;
    for (const k of n.children) {
      const found = walk(k, [...above, n.id]);
      if (found) return found;
    }
    return null;
  };
  for (const r of [...outline.roots, ...(outline.unplaced ? [outline.unplaced] : [])]) {
    const found = walk(r, []);
    if (found) return found;
  }
  return [];
}
