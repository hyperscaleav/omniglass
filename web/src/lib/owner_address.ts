import { createMemo } from "solid-js";
import { useRead } from "./read";
import { componentsQuery } from "./components";
import { systemsQuery } from "./systems";
import { locationsQuery } from "./locations";
import { componentAddress, systemAddress, wherePath } from "./system_name";

// What tells two places of one label apart (#3739), the same address the
// Relationships panel puts beside the other end of a relationship: a system's
// location, and the system a component is in. The three lists are read once
// there is a row to name; a place the reader may not list has no address.
export function useOwnerAddress(need: () => boolean): (kind: string, id: string) => string | undefined {
  return useOwner(need).address;
}

// The whole path of a place, root first and joined with " / ", as the page's
// breadcrumb reads, for a panel with room for all of it (#3739).
export function useOwnerPath(need: () => boolean): (kind: string, id: string) => string | undefined {
  return useOwner(need).path;
}

function useOwner(need: () => boolean) {
  const gate = () => need() && ([] as const);
  const systems = useRead(systemsQuery, gate);
  const components = useRead(componentsQuery, gate);
  const locations = useRead(locationsQuery, gate);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
  const address = (kind: string, id: string) => {
    if (kind === "system") {
      const hit = systemById().get(id);
      return hit ? systemAddress(hit, hit.location_id ? locationById().get(hit.location_id) : undefined) : undefined;
    }
    const hit = componentById().get(id);
    return hit ? componentAddress(hit, systemById(), locationById()) : undefined;
  };
  const path = (kind: string, id: string) => {
    const hit = (kind === "system" ? systemById() : componentById()).get(id);
    return hit ? wherePath(hit, kind === "system" ? "system" : "component", systemById(), locationById()).join(" / ") || undefined : undefined;
  };
  return { address, path };
}
