// The Telemetry list's model (#3093, the #3061 design): every value a
// component holds as one item, and the four groupings of them as one list of
// entries a table renders. Pure: the tab owns the reads, this shapes them.
import type { ValueOriginBody } from "../api/api.gen";
import type { EffectiveMetric } from "./component_metrics";
import type { EffectiveProperty } from "./component_properties";
import { tableKeys, type ComponentInstance, type ComponentKeyInstances } from "./component_instances";
import { instanceName, type ProbeRow } from "./component_leaf";
import { emitKey, type Driver } from "./drivers";
import { entityLabel } from "./entities";
import { instanceGroups, naturalCompare, nounWords, type InstanceGroup } from "./instance_groups";
import { isLifecycleDate, isLifecycleMetric } from "./lifecycle";
import { lastObserved, type Observation } from "./last_observed";

export type Lane = "property" | "metric";
export type KindFilter = "all" | Lane;
export type GroupBy = "none" | "key" | "instance" | "kind";
export const GROUP_BYS: readonly GroupBy[] = ["none", "key", "instance", "kind"];
export const DEFAULT_GROUP: GroupBy = "key";

// One value: a key's own value (instance "") or one instance of a key read
// from a table, or a probe's last result.
export type TelemetryItem = {
  id: string;
  key: string;
  label: string;
  lane: Lane;
  instance: string;
  // The table read the instance is a row of.
  group?: InstanceGroup;
  value: unknown;
  unit?: string;
  presence: "live" | "missing";
  // A missing instance's lifecycle (since when, when it leaves).
  cell?: ComponentInstance;
  observed: Observation;
  // A calc rule gives the value (#4268): it is judged by its rule, not by a
  // poll, and problem says why it may no longer be true.
  calc?: { problem?: CalcProblem };
  // The poll interval the driver declares for the key, when known.
  intervalMs?: number;
  // The contract's default stands in: the component has not reported it.
  isDefault: boolean;
  origin?: ValueOriginBody | null;
  probe?: boolean;
  // A probe's endpoint: its result is recorded per endpoint.
  endpoint?: string;
};

export type CalcProblem = NonNullable<EffectiveMetric["calculation_problem"]>;
const calcOf = (v: { source_rule_id?: string; calculation_problem?: CalcProblem }): TelemetryItem["calc"] => (v.source_rule_id ? { problem: v.calculation_problem } : undefined);

export type TelemetryReads = {
  properties: EffectiveProperty[];
  metrics: EffectiveMetric[];
  instances: ComponentKeyInstances[];
  probes: ProbeRow[];
  intervals: ReadonlyMap<string, number>;
};

const present = (v: unknown) => v !== null && v !== undefined;

// telemetryItems is every value the reads hold, each once. A key drawn from a
// table (or declared with static instances) appears as its instances only; a
// lifecycle key stays on Overview's Lifecycle card.
export function telemetryItems(r: TelemetryReads): TelemetryItem[] {
  const drawn = tableKeys(r.instances);
  const tabled = new Set(drawn.map((k) => k.key));
  const out: TelemetryItem[] = [];
  for (const p of r.properties) {
    const value = p.value ?? p.reconciliation?.is;
    const key = p.property_type_name;
    if (!present(value) || tabled.has(key) || isLifecycleDate(key)) continue;
    out.push({
      id: `${key}@`, key, label: entityLabel({ name: key, label: p.label }), lane: "property", instance: "", value, presence: "live",
      observed: lastObserved({ kind: "property", property: p }), intervalMs: r.intervals.get(key), calc: calcOf(p),
      // An only-observed property's origin is the reconciliation's.
      isDefault: p.value_origin?.kind === "default", origin: p.value_origin ?? p.reconciliation?.is_origin,
    });
  }
  for (const m of r.metrics) {
    const key = m.metric_type_name;
    if (!(m.from_contract || m.is_sampled) || !present(m.value) || tabled.has(key) || isLifecycleMetric(key)) continue;
    const label = entityLabel({ name: key, label: m.label });
    // A metric several endpoints collect (#1020) is listed by each one's
    // latest, its instances named by endpoint, not once by the newest.
    const spread = (m.instances ?? []).filter((i) => (i.presence ?? "live") === "live");
    if ((m.instance_count ?? 0) > 1 && spread.length > 1) {
      const group = spreadGroup(key, spread.every((i) => i.endpoint));
      for (const i of spread) {
        // The calc rule's own value among them is dated by its rule.
        const calc = i.value_origin?.kind === "calculated" && i.value_origin.rule_id === m.source_rule_id ? calcOf(m) : undefined;
        out.push({
          id: `${key}@${i.instance}`, key, label, lane: "metric", instance: i.instance, group, value: i.value, unit: m.unit, presence: "live",
          observed: lastObserved(calc ? { kind: "metric", metric: m } : { kind: "metric-instance", instance: i }), calc, intervalMs: r.intervals.get(key), isDefault: false, origin: i.value_origin,
        });
      }
      continue;
    }
    out.push({
      id: `${key}@`, key, label, lane: "metric", instance: "", value: m.value, unit: m.unit, presence: "live",
      observed: lastObserved({ kind: "metric", metric: m }), intervalMs: r.intervals.get(key), calc: calcOf(m), isDefault: !m.is_sampled, origin: m.value_origin,
    });
  }
  for (const p of r.probes) {
    out.push({
      id: `probe:${p.key}`, key: p.check, label: r.probes.length > 1 ? `${p.label} (${p.endpoint})` : p.label, lane: "property", instance: "",
      value: p.word, presence: "live", observed: lastObserved({ kind: "probe", probe: p }), isDefault: false, probe: true, endpoint: p.endpoint, origin: probeOrigin(p.endpoint),
    });
  }
  for (const g of instanceGroups(drawn)) {
    for (const row of g.rows) {
      for (const k of g.keys) {
        const c = row.cells.get(k.key);
        if (!c) continue;
        const lane: Lane = k.lane === "metric" ? "metric" : "property";
        out.push({
          id: `${k.key}@${row.instance}`, key: k.key, label: entityLabel({ name: k.key, label: k.label }), lane, instance: row.instance, group: g,
          value: c.value, unit: k.unit, presence: c.presence === "missing" ? "missing" : "live", cell: c,
          observed: lastObserved({ kind: "instance", lane, cell: c }), intervalMs: r.intervals.get(k.key), isDefault: false, origin: c.value_origin,
        });
      }
    }
  }
  return out;
}

// probeOrigin is where a probe's result came from: the outpost's own probe
// over the endpoint, in the words the value reads use for a probed value
// (internal/valueorigin's Label and Summary). The reachability read that
// carries the result names its endpoint but serves no origin of its own.
export function probeOrigin(endpoint: string): ValueOriginBody {
  return { kind: "probed", endpoint, label: `outpost, ${endpoint}`, summary: `Reported by the outpost itself over ${endpoint}.` };
}

// spreadGroup is the instances of a metric several endpoints collect: named
// "endpoint" when every one is an endpoint of the component (the server says
// which), "instance" when one is not (the owner-level series, a push). It is
// no table read, so it has nothing to remove.
function spreadGroup(key: string, endpoints: boolean): InstanceGroup {
  return { id: `spread:${key}`, noun: endpoints ? "endpoint" : "instance", keys: [], rows: [], reads: [] };
}

// everyMs reads a driver's schedule.every ("30s", "1.5m", "250ms", "2h").
export function everyMs(every?: string): number | undefined {
  const m = every?.match(/^(\d+(?:\.\d+)?)(ms|s|m|h)$/);
  if (!m) return undefined;
  return Number(m[1]) * { ms: 1, s: 1000, m: 60_000, h: 3_600_000 }[m[2] as "ms" | "s" | "m" | "h"];
}

// driverIntervals is how often each key is read: the fastest poll emitting
// it among the drivers this component's endpoints run, matched by id, since
// an operator's local driver may share a shipped driver's name (#2496).
export function driverIntervals(drivers: Driver[], running: string[]): Map<string, number> {
  const out = new Map<string, number>();
  const mine = new Set(running);
  for (const d of drivers) {
    if (!mine.has(d.id)) continue;
    for (const poll of d.spec?.polls ?? []) {
      const ms = everyMs(poll.schedule?.every);
      if (!ms) continue;
      for (const e of poll.emits ?? []) {
        if (!e.name) continue;
        const key = emitKey(e.name).key;
        out.set(key, Math.min(out.get(key) ?? Infinity, ms));
      }
    }
  }
  return out;
}

// spanWords is a duration as a reader says it: "45 s", "2 min", "3 h", "2 d".
export function spanWords(ms: number): string {
  const s = Math.round(ms / 1000);
  if (s < 90) return `${s} s`;
  const m = Math.round(s / 60);
  if (m < 90) return `${m} min`;
  const h = Math.round(m / 60);
  return h < 36 ? `${h} h` : `${Math.round(h / 24)} d`;
}

export const STALE_FALLBACK_MS = 10 * 60_000;

const CALC_PROBLEM_WORDS: Record<CalcProblem, string> = {
  failing: "Its calc rule failed the last time it ran",
  no_members: "The system has no member for its calc rule to read",
  stale_input: "Its calc rule left out an input that was not observed for an hour",
  missing_input: "An input of its calc rule has no value",
  overdue: "Its calc rule has not worked it out for over an hour",
  not_running: "Its calc rule is not running here",
};

// staleness: a live value whose real last observation is older than three of
// its poll intervals (ten minutes when the interval is unknown). A stored
// time that is no observation never goes stale; a missing instance says
// missing instead. A calculated value has no poll: it warns when the read says
// something is wrong with its rule (#4268).
export function staleness(it: TelemetryItem, now: number): { why: string } | undefined {
  if (it.calc) {
    return it.calc.problem ? { why: CALC_PROBLEM_WORDS[it.calc.problem] } : undefined;
  }
  if (!it.observed.exact || !it.observed.at || it.presence !== "live") return undefined;
  const age = now - Date.parse(it.observed.at);
  const limit = it.intervalMs ? 3 * it.intervalMs : STALE_FALLBACK_MS;
  if (!(age > limit)) return undefined;
  return { why: `Not observed for ${spanWords(age)}; ${it.intervalMs ? `its poll runs every ${spanWords(it.intervalMs)}` : "its poll interval is unknown"}` };
}

// instanceLabel names an instance by its table's noun ("Port ge1"); an own
// value has none.
export function instanceLabel(it: Pick<TelemetryItem, "instance" | "group">): string {
  if (!it.instance) return "";
  return `${it.group ? nounWords(it.group.noun).title : "Instance"} ${instanceName(it.instance)}`;
}

export function filterItems(items: TelemetryItem[], kind: KindFilter, text: string): TelemetryItem[] {
  const q = text.trim().toLowerCase();
  return items.filter((x) => (kind === "all" || x.lane === kind) && (!q || `${x.label} ${x.key} ${instanceLabel(x)}`.toLowerCase().includes(q)));
}

const byName = (a: TelemetryItem, b: TelemetryItem) => a.label.localeCompare(b.label) || naturalCompare(a.instance, b.instance);

// A key's row under group by key: its own value, its instances, or both.
export type KeyRow = { id: string; key: string; label: string; lane: Lane; unit?: string; probe?: boolean; own?: TelemetryItem; instances: TelemetryItem[]; group?: InstanceGroup };

// Plain is a row in the flat list and under a kind (naming its instance);
// indent sits under an instance header; folded is an instance holding one
// key, its header folded into the row; sub is an instance under its expanded
// key row.
export type ItemVariant = "plain" | "indent" | "folded" | "sub";

export type TelemetryEntry =
  | { kind: "group"; id: string; level: 1 | 2; label: string }
  | { kind: "key"; id: string; row: KeyRow }
  | { kind: "item"; id: string; item: TelemetryItem; variant: ItemVariant; folded?: string };

export function keyRows(items: TelemetryItem[]): KeyRow[] {
  const m = new Map<string, TelemetryItem[]>();
  // A probe is its own row: one check may run on each endpoint.
  for (const x of items) {
    const id = x.probe ? x.id : x.key;
    m.set(id, [...(m.get(id) ?? []), x]);
  }
  return [...m.entries()]
    .map(([id, xs]) => {
      const inst = xs.filter((x) => x.instance).sort((a, b) => naturalCompare(a.instance, b.instance));
      return { id, key: xs[0].key, label: xs[0].label, lane: xs[0].lane, unit: xs[0].unit, probe: xs[0].probe, own: xs.find((x) => !x.instance), instances: inst, group: inst[0]?.group };
    })
    .sort((a, b) => a.label.localeCompare(b.label));
}

// The instance grouping keys on what the driver declared: a table's row
// noun, merging two polls that declare the same noun by instance id, never
// two different nouns. A table with no noun stands alone, named by its polls.
function nounOf(g: InstanceGroup): { id: string; noun: string; label: (n: number) => string } {
  if (g.noun) return { id: `noun:${g.noun}`, noun: g.noun, label: (n) => `${nounWords(g.noun).titleMany} · ${n}` };
  const polls = [...new Set(g.reads.map((r) => r.poll))].join(", ") || g.id;
  return { id: `poll:${g.id}`, noun: "", label: (n) => `Instances (${polls}) · ${n}` };
}

const item = (x: TelemetryItem, variant: ItemVariant, folded?: string): TelemetryEntry => ({ kind: "item", id: `${variant}:${x.id}`, item: x, variant, folded });

// glanceEntries is the At a glance section's list (#3162): a key row per
// starred key the owner holds, in star order (the driver's, not the label's),
// a key with instances carrying them as on Telemetry and its sub-rows only when
// expanded. A probe is no driver's emit, so it is never starred.
export function glanceEntries(items: TelemetryItem[], keys: readonly string[], expanded: ReadonlySet<string>): TelemetryEntry[] {
  const rows = new Map(keyRows(items.filter((x) => !x.probe)).map((r) => [r.key, r]));
  return keys.flatMap((k) => {
    const r = rows.get(k);
    if (!r) return [];
    return [{ kind: "key", id: `key:${r.id}`, row: r } as TelemetryEntry, ...(r.instances.length && expanded.has(r.key) ? r.instances.map((x) => item(x, "sub")) : [])];
  });
}

// listEntries lays the items out under one grouping. expanded holds the keys
// whose instance sub-rows are open (group by key).
export function listEntries(items: TelemetryItem[], group: GroupBy, expanded: ReadonlySet<string>, ownLabel: string): TelemetryEntry[] {
  if (group === "none") return [...items].sort(byName).map((x) => item(x, "plain"));
  if (group === "kind") {
    return (["property", "metric"] as Lane[]).flatMap((lane) => {
      const xs = items.filter((x) => x.lane === lane).sort(byName);
      if (!xs.length) return [];
      return [{ kind: "group", id: `kind:${lane}`, level: 1, label: `${lane === "property" ? "Properties" : "Metrics"} · ${xs.length}` } as TelemetryEntry, ...xs.map((x) => item(x, "plain"))];
    });
  }
  if (group === "key") {
    return keyRows(items).flatMap((r) => [
      { kind: "key", id: `key:${r.id}`, row: r } as TelemetryEntry,
      ...(r.instances.length && expanded.has(r.key) ? r.instances.map((x) => item(x, "sub")) : []),
    ]);
  }
  const own = items.filter((x) => !x.instance).sort(byName);
  const nouns = new Map<string, { id: string; noun: string; label: (n: number) => string; byInstance: Map<string, TelemetryItem[]> }>();
  for (const x of items.filter((x) => x.instance && x.group)) {
    const n = nounOf(x.group!);
    const entry = nouns.get(n.id) ?? { ...n, byInstance: new Map<string, TelemetryItem[]>() };
    entry.byInstance.set(x.instance, [...(entry.byInstance.get(x.instance) ?? []), x]);
    nouns.set(n.id, entry);
  }
  const out: TelemetryEntry[] = [];
  if (own.length) out.push({ kind: "group", id: "own", level: 1, label: `${ownLabel} · ${own.length}` }, ...own.map((x) => item(x, "plain")));
  for (const n of [...nouns.values()].sort((a, b) => a.id.localeCompare(b.id))) {
    out.push({ kind: "group", id: n.id, level: 1, label: n.label(n.byInstance.size) });
    for (const [inst, xs] of [...n.byInstance.entries()].sort((a, b) => naturalCompare(a[0], b[0]))) {
      const name = n.noun ? `${nounWords(n.noun).title} ${instanceName(inst)}` : instanceName(inst);
      if (xs.length === 1) out.push(item(xs[0], "folded", name));
      else out.push({ kind: "group", id: `${n.id}/${inst}`, level: 2, label: name }, ...xs.sort(byName).map((x) => item(x, "indent")));
    }
  }
  return out;
}

// The list's address (?group=, ?kind=): an unknown value reads as the default.
export const parseGroup = (raw?: string): GroupBy => (GROUP_BYS as readonly string[]).includes(raw ?? "") ? (raw as GroupBy) : DEFAULT_GROUP;
export const parseKind = (raw?: string): KindFilter => (raw === "property" || raw === "metric" ? raw : "all");
