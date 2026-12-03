// The component leaf's derivations (#637): the membership rows the leaf lists
// and the collection card's state. Pure, so the one distinction the card
// exists to make is pinned with no DOM: a healthy outpost with a stale sample
// means the component or the path, not collection, and that sentence is why
// outposts need no zoom of their own.

import { locationIndex, type FleetSystem, type FleetView } from "./fleet";
import { systemAddress } from "./system_name";
import { sortAlarms, type Alarm } from "./alarms";
import type { SeverityLevel } from "./severity";
import type { EffectiveMetricBody, EffectivePropertyBody, ValueOriginBody } from "../api/api.gen";
import type { Member } from "./members";
import type { Outpost } from "./outposts";
import { outpostStatus } from "./outposts";
import type { ReachEndpoint } from "./reachability";
import { STALENESS_WINDOW_MS, endpointWord, lastSeenAt, layerUp, layerWord } from "./reachability";
import { pollsHeld, portClosedDatagram, silentDatagram } from "./session";
import { entityLabel } from "./entities";
import { isLifecycleDate, isLifecycleMetric } from "./lifecycle";

// The leaf's poll (#934): a monitoring console's component view moves as
// collection arrives. The component's own reads (reachability, vitals, and
// its alarms with the health they make) poll at the cadence of the sibling
// live surfaces (a rule's detail, the Simulation section); the outpost behind
// each endpoint (usually one) at a slower cadence, its heartbeat moving no
// faster. Nothing it polls grows with the fleet: no fleet view, no outpost
// list. TanStack holds an interval while the tab is hidden.
export const LEAF_POLL_MS = 5_000;
export const LEAF_OUTPOST_POLL_MS = 10_000;

export type CollectionState = {
  // collecting: fresh sample, outpost live. component-or-path: the sample went
  // stale while the outpost stayed live, so collection is fine and the component or
  // the route to it is not. outpost-offline: the outpost itself stopped
  // heartbeating, so staleness says nothing about the component. down: the
  // component answered, badly, which is a component fact and not a collection one.
  // rejected and session-down (#1059): the endpoint's held session refused or
  // gave up, so its polls stopped or fail while the probes beside them keep
  // delivering, and freshness alone would read collecting. A gate the probe
  // set with no session held reads rejected too where it holds the polls
  // (#1110, lib/session's pollsHeld).
  // listening: a push endpoint (#1024), which the server hosts and a sender
  // posts to; silence is never read as down, so it has no other state.
  kind: "collecting" | "component-or-path" | "outpost-offline" | "no-outpost" | "down" | "no-answer" | "port-closed" | "rejected" | "session-down" | "unknown" | "listening";
  outpost?: string;
};

// Collection is judged by when the endpoint last delivered anything (the
// server's last_seen), not by its reachability health: a driver endpoint
// never gets a health, yet its batches say it is collecting (#933). Before
// any stamp a health's own time stands in, which can only read older. Only
// a probe endpoint carries a health, and only its down value says more than
// freshness does.
export function collectionState(iface: ReachEndpoint, outpost: Outpost | undefined, now: number = Date.now()): CollectionState {
  if (iface.webhook) return { kind: "listening" };
  // No outpost at all is its own state (#1454), not an offline one: an outpost that
  // does not exist cannot have stopped heartbeating.
  const missing = !outpost;
  const outpostDown = !!outpost && outpostStatus(outpost, now) !== "up";
  const last = lastSeenAt(iface) ?? iface.reachability?.ts ?? null;
  if (!last) return { kind: missing ? "no-outpost" : outpostDown ? "outpost-offline" : "unknown", outpost: iface.outpost };
  if (now - new Date(last).getTime() > STALENESS_WINDOW_MS) return { kind: missing ? "no-outpost" : outpostDown ? "outpost-offline" : "component-or-path", outpost: iface.outpost };
  if (iface.session?.state === "rejected" || pollsHeld(iface)) return { kind: "rejected", outpost: iface.outpost };
  if (iface.session?.state === "down") return { kind: "session-down", outpost: iface.outpost };
  if (endpointWord(iface, now) === "down" && portClosedDatagram(iface)) return { kind: "port-closed", outpost: iface.outpost };
  if (endpointWord(iface, now) === "down" && silentDatagram(iface)) return { kind: "no-answer", outpost: iface.outpost };
  if (endpointWord(iface, now) === "down") return { kind: "down", outpost: iface.outpost };
  return { kind: "collecting", outpost: iface.outpost };
}

export type MembershipRow = {
  system: string;
  label: string;
  // The room the system sits in, when the view knows it: two memberships can
  // legally read the same label (each the first of its kind in its own room),
  // and the room is what tells them apart.
  where?: string;
  primary: boolean;
  // The uuid to drill to, resolved through the fleet view when the bare name
  // is unique there; null when ambiguous (two systems may legally share a
  // name under different placements) or out of the caller's view, in which
  // case the row renders undrillable rather than guessing.
  systemId: string | null;
};

export function membershipRows(members: Member[], view: FleetView): MembershipRow[] {
  const byId = new Map((view.systems ?? []).map((s) => [s.id, s]));
  const byName = new Map<string, FleetSystem[]>();
  for (const s of view.systems ?? []) {
    const list = byName.get(s.name);
    if (list) list.push(s);
    else byName.set(s.name, [s]);
  }
  const rooms = locationIndex(view);
  // A system named for its room (the field's commonest naming) would
  // read "Huddle Room  Huddle Room": the room only tells rows apart when
  // it says something the label does not (the one rule, lib/system_name.ts).
  const whereOf = (s: FleetSystem) => systemAddress(s, s.location ? rooms.get(s.location) : undefined);
  return members.map((m) => {
    // The wire carries the uuid (system_id); resolve by it, and fall back to
    // the bare name only when the wire lacks it and the name is unique.
    const direct = m.system_id ? byId.get(m.system_id) : undefined;
    if (direct) {
      return { system: m.system, label: entityLabel(direct), where: whereOf(direct), primary: m.primary, systemId: direct.id };
    }
    const hits = byName.get(m.system) ?? [];
    return {
      system: m.system,
      label: hits.length === 1 ? entityLabel(hits[0]) : m.system,
      where: hits.length === 1 ? whereOf(hits[0]) : undefined,
      primary: m.primary,
      systemId: m.system_id ?? (hits.length === 1 ? hits[0].id : null),
    };
  });
}

// The dispatch facts (#786): what a truck roll or an RMA needs, derived
// pure from the three reads the leaf adds.

// sourceRule and sourceRuleId name the calc rule whose calculated value the
// row is, when one is (#999, #1018).
export type IdentityRow = { name: string; label: string; value: unknown; sourceRule?: string; sourceRuleId?: string };

// runningDrivers names the drivers a component's endpoints were attached with
// (#2901), each once, in the order its endpoints list them. The product's
// driver is only the suggestion an attach starts from; this is what runs.
export function runningDrivers(endpoints: { component_id?: string; driver?: string }[], componentId: string): string[] {
  const names = endpoints.filter((e) => e.component_id === componentId && !!e.driver).map((e) => e.driver!);
  return [...new Set(names)];
}

// identityRows keeps every property that resolves to a value (an explicit
// set, a calc rule's value, or the contract default), and otherwise what the
// component reports for it: a property only observed (a polled input, a
// firmware the device names) carries no value, only its reconciliation's is.
// Model, serial, firmware are the point, but the rule is a value's presence,
// not a hand-kept key list.
export function identityRows(props: EffectivePropertyBody[]): IdentityRow[] {
  return (props ?? [])
    .map((p) => ({ p, value: p.value ?? p.reconciliation?.is }))
    .filter(({ p, value }) => value !== null && value !== undefined && !isLifecycleDate(p.property_type_name))
    .map(({ p, value }) => {
      const row: IdentityRow = { name: p.property_type_name, label: entityLabel({ name: p.property_type_name, label: p.label }), value };
      if (p.source_rule && p.source_rule_id) Object.assign(row, { sourceRule: p.source_rule, sourceRuleId: p.source_rule_id });
      return row;
    });
}

// sourceRule and sourceRuleId name the calc rule that derived the value, when
// one did (#999). spread is present only when the metric has more than one
// live instance (#1020): the row shows the newest, and says which and of how
// many; a single-instance metric carries none and reads as it always did.
export type VitalRow = { name: string; label: string; value: unknown; unit?: string; sampled: boolean; sourceRule?: string; sourceRuleId?: string; origin?: ValueOriginBody; spread?: VitalSpread };

// unit is the metric type's display unit, carried by the read (#1550) so the
// row never shows a bare number; absent when the type names none.

// One live instance's latest sample, and the spread a multi-instance row
// carries: the instance shown, how many there are, and each one's latest,
// newest first (the server's order). A key with one instance and several
// observers spreads over its observers instead, each line's instance then
// naming the observer.
export type VitalInstance = { instance: string; value: unknown; ts: string; endpoint: boolean; origin?: ValueOriginBody };
export type VitalSpread = { shown: string; count: number; instances: VitalInstance[] };

// vitalRows is the same rule over the metric lane, with the live-series
// marker: a sampled row is the component speaking, an unsampled one is the
// contract's default standing in.
export function vitalRows(metrics: EffectiveMetricBody[]): VitalRow[] {
  return (metrics ?? [])
    .filter((m) => m.value !== null && m.value !== undefined && !isLifecycleMetric(m.metric_type_name))
    .map((m) => {
      const row: VitalRow = { name: m.metric_type_name, label: entityLabel({ name: m.metric_type_name, label: m.label }), value: m.value, sampled: m.is_sampled };
      if (m.unit) row.unit = m.unit;
      if (m.value_origin) row.origin = m.value_origin;
      if (m.source_rule && m.source_rule_id) Object.assign(row, { sourceRule: m.source_rule, sourceRuleId: m.source_rule_id });
      if ((m.instance_count ?? 0) > 1 && m.instances?.length) {
        // The read lists missing and ended table rows too (#2887); the spread
        // is the live series alone.
        const live = m.instances.filter((i) => (i.presence ?? "live") === "live");
        row.spread = { shown: m.instance ?? "", count: m.instance_count, instances: live.map((i) => ({ instance: i.instance, value: i.value, ts: i.ts, endpoint: i.endpoint, origin: i.value_origin })) };
      } else if ((m.observers?.length ?? 0) > 1) {
        // One instance, several observers (ADR-2877): two endpoints reading
        // the component's own value. The row shows the newest observer's and
        // spreads over each one's latest, named by its observer.
        const obs = m.observers!;
        row.spread = { shown: m.source ?? "", count: obs.length, instances: obs.map((o) => ({ instance: o.source, value: o.value, ts: o.ts, endpoint: o.endpoint, origin: o.value_origin })) };
      }
      return row;
    });
}

// A probe's result is a state kept on transition only (#1595), a property and
// not a metric, so the Vitals card's metric lane never carries it. The
// component's reachability read does: each endpoint's ping and port layers,
// with the time of the last result. The row's label is the property type's own,
// read from the catalog (labels), and the check's name while the catalog has
// not answered or the caller cannot read it.
const PROBE_CHECKS = new Set(["icmp-reachable", "tcp-open"]);

export type ProbeRow = { key: string; check: string; label: string; word: string; up: boolean; ts: string; endpoint: string };

export function probeRows(endpoints: ReachEndpoint[], labels: ReadonlyMap<string, string | undefined> = new Map()): ProbeRow[] {
  return (endpoints ?? []).flatMap((e) =>
    (e.layers ?? [])
      .filter((l) => PROBE_CHECKS.has(l.check))
      .map((l) => ({ key: `${e.endpoint}:${l.check}`, check: l.check, label: entityLabel({ name: l.check, label: labels.get(l.check) }), word: layerWord(l), up: layerUp(l), ts: l.ts, endpoint: e.endpoint })),
  );
}

// vitalValueText is how a metric's value reads on the console (#1550): a
// number keeps at most two decimals (a poll of 0.1527895 ms reads 0.15), a
// whole number stays whole, and a small one keeps two significant digits
// rather than rounding to 0. Anything that is not a finite number is shown as
// it came. The raw value stays on the title and in the API.
export function vitalValueText(value: unknown): string {
  if (typeof value !== "number" || !Number.isFinite(value)) return String(value);
  const fixed = Number(value.toFixed(2));
  return String(fixed === 0 && value !== 0 ? Number(value.toPrecision(2)) : fixed);
}

// instanceName is how an instance reads on the console: its name, or
// "owner-level" for the empty instance (a calculated sample, or a push that
// named no endpoint), which is no endpoint at all.
export function instanceName(instance: string): string {
  return instance || "owner-level";
}

// spreadSummary is a multi-instance row's caption: "latest of 2 endpoints
// (tcp)". It counts endpoints when every instance names one the component
// has (the server says which), and instances otherwise: the owner-level
// series, or an instance a push named, is no endpoint.
export function spreadSummary(spread: VitalSpread): string {
  const noun = spread.instances.every((i) => i.endpoint) ? "endpoints" : "instances";
  return `latest of ${spread.count} ${noun} (${instanceName(spread.shown)})`;
}

// leafAlarmSince: the component has no transitions read, so since-when comes
// from what took it down: the worst ACTIVE alarm and its age. Null when
// nothing is actively wrong (a cleared alarm is history, not a state).
export function leafAlarmSince(alarms: Alarm[], now: number, levels?: SeverityLevel[] | null): { message: string; severity: string; ts: string; ms: number } | null {
  const active = sortAlarms((alarms ?? []).filter((a) => a.active), levels);
  if (active.length === 0) return null;
  const worst = active[0];
  return { message: worst.message, severity: worst.severity, ts: worst.raised_at, ms: now - Date.parse(worst.raised_at) };
}

// dotHealth reads the component's health off the fleet projection: any
// system's dot for it carries the component's OWN health, the same value
// wherever it appears.
export function dotHealth(view: FleetView, componentId: string): string | null {
  for (const s of view.systems ?? []) {
    for (const d of s.dots ?? []) {
      if (d.component === componentId) return d.health ?? null;
    }
  }
  return null;
}
