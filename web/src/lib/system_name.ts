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

// systemOwnName is what a header says when the address cannot (#3314). A system
// made without a label is labelled after its place, so label and address are the
// same words and the address is dropped; then nothing names the system itself.
// This gives back its own name, only in that case and only when the name says
// something the label does not.
export function systemOwnName(system: Labelled, location: Labelled | null | undefined): string | undefined {
  if (!location || systemAddress(system, location) !== undefined) return undefined;
  return system.name !== entityLabel(system) ? system.name : undefined;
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

// wherePath is where a thing is, root first, the way the page's breadcrumb
// reads: the locations from the top down to the one it is at, then, for a
// component, the system it is in as the last step. A component in no system
// the reader sees uses its own location. A step that only repeats the thing's
// own label is left out, and so is one that repeats the step before it.
// Pure: the lists come as maps by id.
type Step = Labelled & { id: string; location_id?: string; parent_id?: string; system_id?: string };
export function wherePath(
  subject: Step,
  kind: "system" | "component",
  systems: ReadonlyMap<string, Step>,
  locations: ReadonlyMap<string, Step>,
): string[] {
  const system = kind === "component" && subject.system_id ? systems.get(subject.system_id) : undefined;
  const up: string[] = [];
  if (system) up.push(entityLabel(system));
  let at = locations.get((system ?? subject).location_id ?? "");
  for (let n = 0; at && n < 12; n++, at = at.parent_id ? locations.get(at.parent_id) : undefined) up.push(entityLabel(at));
  const own = entityLabel(subject);
  return up.reverse().filter((t, i, all) => t !== own && t !== all[i - 1]);
}
