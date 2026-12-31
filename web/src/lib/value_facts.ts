// What a property row in a widget knows beside its changes (#1832): when
// collection last observed the value, and where it came from. It reads what
// the Telemetry tab reads and joins them the same way (lib/telemetry), plus the
// endpoints, for a key recorded once per endpoint. Each read may be refused on
// its own, and then only its part is missing.
import { query } from "@solidjs/router";
import { componentInstances } from "./component_instances";
import { probeRows } from "./component_leaf";
import { effectiveProperties } from "./component_properties";
import { liveRead } from "./live";
import { ownerProperties } from "./owner_properties";
import { getReachability, lastSeenAt, type ReachEndpoint } from "./reachability";
import { probeOrigin, telemetryItems, type TelemetryItem } from "./telemetry";

export type ValueFacts = { items: TelemetryItem[]; endpoints: ReachEndpoint[] };

export async function valueFacts(kind: "component" | "system", id: string): Promise<ValueFacts> {
  // A refusal is an empty part. Any other failure fails the read, so it is
  // tried again and the last answer stays.
  const or = <T>(read: Promise<T>, none: T) =>
    read.catch((err: { status?: number } | null) => {
      if (err?.status === 403 || err?.status === 404) return none;
      throw err;
    });
  const [properties, instances, reach] = await Promise.all([
    or(kind === "system" ? ownerProperties("system", id) : effectiveProperties(id), []),
    kind === "component" ? or(componentInstances(id), []) : [],
    kind === "component" ? or(getReachability(id), undefined) : undefined,
  ]);
  const endpoints = reach?.endpoints ?? [];
  return { items: telemetryItems({ properties, metrics: [], instances, probes: probeRows(endpoints), intervals: new Map() }), endpoints };
}

// An unchanged value moves no topic, only its age (#4433), so this read also
// follows the checks.
export const valueFactsLive = liveRead("value-facts", valueFacts, (kind, id) => [`${kind}:${id}`], undefined, { observed: true });
// The same read taken once, with no topic: for a device past the bound below.
export const valueFactsOnce = query(valueFacts, "value-facts-once");

// How many of a widget's devices read their facts on opening and follow them,
// each with three reads and one topic. A watch takes 32 topics for the whole
// page, so a widget over a fleet must not take one for each device.
export const FACTS_LIVE_DEVICES = 8;

// factsFor is one row's part: its value's item, and its endpoint when the row
// is one endpoint's.
export function factsFor(f: ValueFacts | undefined, key: string, instance: string): { item?: TelemetryItem; seen?: string; origin?: TelemetryItem["origin"] } {
  if (!f) return {};
  // A probe's result is an item of its endpoint, not of an instance.
  const item = f.items.find((x) => x.key === key && (x.probe ? x.endpoint === instance : x.instance === instance));
  const endpoint = instance ? f.endpoints.find((e) => e.endpoint === instance) : undefined;
  return {
    item,
    // The value's own time first: an endpoint still answering says nothing
    // about a value whose poll has stopped.
    seen: item?.observed.at ?? (endpoint ? lastSeenAt(endpoint) : undefined) ?? undefined,
    origin: item?.origin ?? (endpoint ? probeOrigin(instance) : undefined),
  };
}
