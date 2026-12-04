import { createMemo, type Accessor } from "solid-js";
import { useQuery } from "@tanstack/solid-query";
import type { DriverStarBody } from "../api/api.gen";
import { can, useMe } from "./auth";
import { DRIVERS_KEY, listDrivers } from "./drivers";

// A driver stars the keys worth seeing at a glance (#3069); a component's are
// the stars of the drivers its endpoints run (#2901), never its product's
// suggested driver. They feed the Timeline's default lanes and the Overview's
// At a glance section.

export type StarredKey = { key: string; lane: DriverStarBody["lane"] };

// joinStars is a component's starred keys: the running drivers in the order
// its endpoints list them, then each driver's own star order, each key once.
// Drivers are matched by id, since an operator's local driver may share a
// shipped driver's name (#2496).
export function joinStars(drivers: readonly { id: string; stars?: DriverStarBody[] | null }[], running: readonly string[]): StarredKey[] {
  const byId = new Map(drivers.map((d) => [d.id, d.stars ?? []]));
  const seen = new Set<string>();
  const out: StarredKey[] = [];
  for (const id of running) {
    for (const s of byId.get(id) ?? []) {
      if (seen.has(s.key)) continue;
      seen.add(s.key);
      out.push({ key: s.key, lane: s.lane });
    }
  }
  return out;
}

// createStarredKeys reads the driver catalog for the given running drivers and
// joins their stars. A caller without driver:read, or a failed read, gets none
// and no error: the lanes start empty and the section does not render.
export function createStarredKeys(running: Accessor<readonly string[]>): Accessor<StarredKey[]> {
  const me = useMe();
  const allowed = () => can(me.data, "driver", "read");
  const driversQ = useQuery(() => ({
    queryKey: DRIVERS_KEY,
    queryFn: listDrivers,
    enabled: running().length > 0 && allowed(),
    staleTime: 60_000,
  }));
  // A catalog another reader left in the cache is not this one's to show.
  return createMemo(() => (allowed() ? joinStars(driversQ.data ?? [], running()) : []), [], {
    equals: (a, b) => a.map((s) => s.key).join() === b.map((s) => s.key).join(),
  });
}
