import { entityLabel, type Labelled } from "./entities";

// How a system is named wherever it is listed (#2757). A company names its
// rooms ("Curie", "Huddle 3") and a building addresses them (the location,
// "Hq Tower 12 01"), and a real fleet has both, so the console shows both, the
// name first and the address beside it, muted.
//
// The address is the label of the location the system sits at. It is left out
// where it would say nothing new: a system with no location, and one named for
// its room (the dev fleet's "Boardroom A" at "Boardroom A"), which reads once.
//
// Pure, so the rule is held without a DOM; components/SystemName.tsx renders it
// and the text-only surfaces (a picker's option, a search row) join it here.
export function systemAddress(system: Labelled, location: Labelled | null | undefined): string | undefined {
  if (!location) return undefined;
  const address = entityLabel(location);
  return address === entityLabel(system) ? undefined : address;
}

// systemWithAddress is the name and its address as one line of text, for a
// surface that cannot lay out two spans (a <select> option, an aria-label).
export function systemWithAddress(system: Labelled, location: Labelled | null | undefined): string {
  const address = systemAddress(system, location);
  return address ? `${entityLabel(system)} · ${address}` : entityLabel(system);
}

// componentAddress is the same idea for a component in a list of them (#3633).
// A product's generated label repeats across a fleet (five "Conferencing Bar"),
// and what tells two apart is the system each one is in. One in no system the
// reader sees reads with its location instead. The two lists come as maps by id,
// since a list asks this once a row.
type ById = ReadonlyMap<string, Labelled>;
export function componentAddress(
  component: Labelled & { system_id?: string; location_id?: string },
  systems: ById,
  locations: ById,
): string | undefined {
  const system = component.system_id ? systems.get(component.system_id) : undefined;
  const place = system ?? (component.location_id ? locations.get(component.location_id) : undefined);
  return systemAddress(component, place);
}

export function componentWithAddress(component: Labelled & { system_id?: string; location_id?: string }, systems: ById, locations: ById): string {
  const address = componentAddress(component, systems, locations);
  return address ? `${entityLabel(component)} · ${address}` : entityLabel(component);
}

// distinctTexts keeps a picker's choices apart (#3633). Two sites can each have
// a "Huddle 1" with a "Conferencing Bar" in it, and then the label and its
// address are the same for both; each one that repeats also says its name.
export function distinctTexts<T extends { name: string; text: string }>(choices: readonly T[]): T[] {
  const seen = new Map<string, number>();
  for (const c of choices) seen.set(c.text, (seen.get(c.text) ?? 0) + 1);
  return choices.map((c) => (seen.get(c.text)! > 1 ? { ...c, text: `${c.text} (${c.name})` } : c));
}
