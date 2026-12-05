import { createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import type { StarredKey } from "./glance";

// What the Timeline's Properties and Metrics lanes show before and after the
// operator picks (#3061). By default a lane shows the keys the driver stars;
// the operator's picks then live in the page's address.

// starredKeys splits the owner's starred keys (its glance view, #3069) into the two lanes,
// each in star order.
export function starredKeys(stars: readonly StarredKey[]): { properties: string[]; metrics: string[] } {
  return {
    properties: stars.filter((s) => s.lane === "property").map((s) => s.key),
    metrics: stars.filter((s) => s.lane === "metric").map((s) => s.key),
  };
}

// laneDefault is a lane's keys before any pick: the starred ones the owner has,
// in the lane's own order.
export function laneDefault(starred: readonly string[], all: readonly string[]): string[] {
  const s = new Set(starred);
  return all.filter((k) => s.has(k));
}

// ownedPicks keeps the picked keys the owner has, in the lane's own order: an
// address names keys by hand, so one the owner lacks (a stale link) is dropped
// rather than read. No pick stays no pick.
export function ownedPicks(picked: readonly string[] | undefined, all: readonly string[]): string[] | undefined {
  if (!picked) return undefined;
  const s = new Set(picked);
  return all.filter((k) => s.has(k));
}

// addAll is the "add all" quick-add: the shown keys plus the suggested ones the
// owner has, in the lane's own order.
export function addAll(shown: readonly string[], suggested: readonly string[], all: readonly string[]): string[] {
  const s = new Set([...shown, ...suggested]);
  return all.filter((k) => s.has(k));
}

// A pick list in a query param: comma-joined keys; "-" is a deliberately empty
// lane (as against no param, which is the default).
export function serializePicks(keys: readonly string[]): string {
  return keys.length ? keys.join(",") : "-";
}

export function parsePicks(v: string | string[] | undefined): string[] | undefined {
  const s = Array.isArray(v) ? v[0] : v;
  if (s === undefined || s === "") return undefined;
  return s === "-" ? [] : s.split(",").filter(Boolean);
}

// createLanePicks holds the operator's picks for the two lanes: in the page's
// address (?properties=, ?metrics=) on a page, as the Telemetry list's grouping
// is, and in the blade's own signals in a blade, so a blade never rewrites the
// page beneath it. undefined is no pick yet (the lane's default shows).
export type LanePicks = {
  properties: () => string[] | undefined;
  setProperties: (keys: string[]) => void;
  metrics: () => string[] | undefined;
  setMetrics: (keys: string[]) => void;
};

export function createLanePicks(host: "page" | "blade"): LanePicks {
  if (host === "page") {
    const [search, setSearch] = useSearchParams();
    return {
      properties: () => parsePicks(search.properties),
      setProperties: (k) => setSearch({ properties: serializePicks(k) }),
      metrics: () => parsePicks(search.metrics),
      setMetrics: (k) => setSearch({ metrics: serializePicks(k) }),
    };
  }
  const [properties, setProperties] = createSignal<string[]>();
  const [metrics, setMetrics] = createSignal<string[]>();
  return { properties, setProperties, metrics, setMetrics };
}
