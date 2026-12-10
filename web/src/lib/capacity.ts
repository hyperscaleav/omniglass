import { api } from "../api/client";
import type { CapacityBody, CapacityPlanBody, CapacityQueueBody, CapacityRoleBody, CapacitySizeInputBody } from "../api/api.gen";
import { describeError, fmtCount } from "./format";
import { formProblems, type FormProblem } from "./form_problems";
import { query } from "@solidjs/router";

// The capacity page's data layer (#3281): the live read of every measured queue
// and the what-if over volumes you name. Both return one shape, so the page
// renders the same layout for each. The page computes nothing: utilization,
// headroom, the bottleneck, the ceiling and the scale action are the server's.

export type Capacity = CapacityBody;
export type CapacityQueue = CapacityQueueBody;

export async function capacityView(): Promise<Capacity> {
  const { data, error } = await api.GET("/platform/capacity");
  if (error) throw error;
  return data as Capacity;
}

export const capacityQuery = query(capacityView, "platform-capacity");

export async function sizeCapacity(body: CapacitySizeInputBody): Promise<Capacity> {
  const { data, error } = await api.POST("/platform/capacity:size", { body });
  if (error) throw error;
  return data as Capacity;
}

export const CAPACITY_REFUSED = "Capacity needs a fleet-wide platform read; yours reaches only part of the fleet.";

// A refusal is the server's answer about the caller's read, given again on every
// retry, so a 4xx is never retried.
export function retryCapacity(failures: number, err: unknown): boolean {
  const status = (err as { status?: number } | null)?.status;
  if (typeof status === "number" && status >= 400 && status < 500) return false;
  return failures < 3;
}

export function capacityRefusal(err: unknown): string {
  if ((err as { status?: number } | null)?.status === 403) return CAPACITY_REFUSED;
  return describeError(err);
}

// pct renders a utilization or headroom ratio as a whole percent; a figure that
// is above zero but under one percent reads "<1%" rather than a false zero.
export function pct(ratio: number): string {
  const p = ratio * 100;
  if (p > 0 && p < 1) return "<1%";
  return `${Math.round(p)}%`;
}

// A bar's fill, clamped: a forecast past 100 percent fills the bar, the label
// still carries the real figure.
export function barWidth(ratio: number): string {
  return `${Math.min(100, Math.max(0, ratio * 100))}%`;
}

export type Tone = "ok" | "near" | "full";

// The tone is the queue's own scale point, the server's scale_at: its target
// measured on the bench, or with none its fallback. Past 100 percent the queue
// cannot keep up. With no scale point given, 80 percent.
export function toneOf(ratio: number, scaleAt?: number): Tone {
  if (ratio >= 1) return "full";
  if (ratio >= (scaleAt ?? 0.8)) return "near";
  return "ok";
}

// LATE_CAUSE says what made the bench's first late step late, in plain words.
const LATE_CAUSE: Record<string, string> = {
  calc_tick: "its calc tick runs late",
  sweep: "its sweep runs late",
  ingest: "its landings start late",
};

// keepUpText is the one short line of limit facts under a queue's bars: where it
// keeps up to, where it stays on time to, and what runs late after that; only
// numbers and the late cause. What the figures mean lives in limitTip. A figure
// the server capped at the largest fleet the bench measured reads "N+": nothing
// past it is claimed. Undefined when the server cannot say either.
export function keepUpText(q: CapacityQueue): string | undefined {
  const full = q.full_at_systems;
  const late = q.late_at_systems;
  if (q.full_at_least && q.late_at_least && full !== undefined) {
    return `Keeps up and on time to ${fmtCount(full)}+ systems.`;
  }
  const parts: string[] = [];
  if (full !== undefined && q.full_at_least) parts.push(`keeps up to ${fmtCount(full)}+ systems`);
  if (late !== undefined) {
    if (late < 0) parts.push("never falls late");
    else if (q.late_at_least) parts.push(`on time to ${fmtCount(late)}+`);
    else {
      const cause = q.late_cause ? LATE_CAUSE[q.late_cause] : undefined;
      parts.push(`on time to ${fmtCount(late)}${cause ? `, then ${cause}` : ""}`);
    }
  }
  if (full !== undefined && !q.full_at_least) {
    parts.push(full < 0 ? "never runs out of room" : `can't keep up at ${fmtCount(full)} systems`);
  }
  if (parts.length === 0) return undefined;
  const s = parts.join(parts.length > 2 || (full !== undefined && !q.full_at_least && late !== undefined) ? "; " : ", ");
  return `${s.charAt(0).toUpperCase()}${s.slice(1)}.`;
}

// targetText is the queue's target as a number; a fallback is marked "(fallback)".
export function targetText(q: CapacityQueue): string | undefined {
  if (q.target === undefined) return undefined;
  return `Target ${pct(q.target)}${q.target_measured ? "" : " (fallback)"}`;
}

// limitTip is the plain-words meaning of a queue's limit line, for its InfoTip.
export function limitTip(q: CapacityQueue): string {
  const out: string[] = [];
  const hasLimit = q.full_at_systems !== undefined || q.late_at_systems !== undefined;
  if (hasLimit) {
    out.push("Keeps up is how many systems one server holds before the queue is full. On time is how many it holds before the target, where work starts to land late.");
  }
  if (q.full_at_least || q.late_at_least) {
    out.push("A figure ending in + is the largest fleet the bench has measured; nothing past it is claimed.");
  }
  if (q.target !== undefined) {
    out.push(q.target_measured ? `Target ${pct(q.target)} was measured on the bench.` : `Target ${pct(q.target)} is a fallback, not measured yet.`);
  }
  if (q.max_measured) out.push("100% was measured flat out on the bench.");
  return out.join(" ");
}

// BASIS_TEXT says, per queue, what its 100 percent is.
export const BASIS_TEXT: Record<string, string> = {
  serial: "One worker; more cores do not help. 100% is that worker busy all the time.",
  resource: "Grows with the host. 100% is all of it in use.",
  estimated: "Estimated: not yet priced from a clean unit.",
};

export function fmtRate(n: number): string {
  if (n >= 100) return fmtCount(Math.round(n));
  if (n >= 10) return n.toFixed(1);
  return n.toFixed(2);
}

// fmtCores renders a role's cores. The server sizes cores in whole numbers,
// so every row reads the same way: "11", never "11.0" beside "3.00".
export function fmtCores(n: number): string {
  return fmtCount(Math.round(n));
}

const UNITS = ["B", "KiB", "MiB", "GiB", "TiB"];
export function fmtBytes(n: number): string {
  let v = n;
  let i = 0;
  while (v >= 1024 && i < UNITS.length - 1) {
    v /= 1024;
    i++;
  }
  return `${i === 0 ? v : v.toFixed(v >= 10 ? 0 : 1)} ${UNITS[i]}`;
}

export const SCALE_TEXT: Record<string, string> = {
  scale_out: "Add workers or replicas",
  scale_up: "Use a bigger database host",
};

const KIND_PREFIX = "evaluation:";

export function isKindRow(q: CapacityQueue): boolean {
  return q.queue.startsWith(KIND_PREFIX);
}

const QUEUE_NAME: Record<string, string> = {
  ingest: "Ingest",
  evaluation: "Evaluation",
  calc_tick: "Calc tick",
  sweep: "Sweep",
  outbox: "Outbox",
  database_pool: "Database pool",
  server_cpu: "Server CPU",
};

// kindLabel turns an evaluation kind id ("component_calc") into plain words
// ("Component calc rules").
export function kindLabel(kind: string): string {
  const words = kind.replaceAll("_", " ").trim();
  return `${words.charAt(0).toUpperCase()}${words.slice(1)} rules`;
}

export function queueName(queue: string): string {
  if (queue.startsWith(KIND_PREFIX)) return kindLabel(queue.slice(KIND_PREFIX.length));
  return QUEUE_NAME[queue] ?? queue;
}

// The queues the platform does not measure yet, by the server's key.
const NOT_MEASURED_NAME: Record<string, string> = {
  worklist_pool: "Worklist pool",
  outpost_poll: "Outpost polls",
};

// notMeasuredName turns a not-measured queue key ("worklist_pool") into plain
// words ("Worklist pool"). A key it does not know reads as words, never as
// the raw key with its underscores.
export function notMeasuredName(queue: string): string {
  const known = NOT_MEASURED_NAME[queue] ?? QUEUE_NAME[queue];
  if (known) return known;
  const w = queue.replaceAll("_", " ").trim();
  return `${w.charAt(0).toUpperCase()}${w.slice(1)}`;
}

// A sizing figure the server marks not_used reads as this, so an empty cell
// never looks like a figure that failed to load.
export const NOT_USED_TEXT = "Not used";

const QUEUE_TIP: Record<string, string> = {
  ingest: "Counts samples landing in storage; bounded by the ingest slots and the database's write rate.",
  evaluation: "Counts the rule evaluations the server runs, not the samples: a rule whose inputs did not change is skipped. One worker runs them, the calc tick and the sweep, so this is that worker's whole time; more cores do not help it.",
  calc_tick: "Counts calc rules recomputed on each tick. Part of the evaluation worker's time.",
  sweep: "Counts one pass every 5 seconds over the event rules' streaks held for their sustain. Part of the evaluation worker's time. Forecast only: the server does not report it yet.",
  outbox: "Counts queued notifications waiting to be delivered; bounded by the outbox workers.",
  database_pool: "Counts the database time the load holds a second; bounded by the database's cores and the pool's size.",
  server_cpu: "Counts the cores' worth of CPU the load takes; bounded by the server's cores.",
};

export function queueTip(queue: string): string {
  if (queue.startsWith(KIND_PREFIX)) return `Counts evaluations of ${queue.slice(KIND_PREFIX.length)} rules; bounded by the evaluator workers.`;
  return QUEUE_TIP[queue] ?? "Counts the work waiting on this pool; bounded by its workers.";
}

// ---- the what-if form ----

export type TypeRow = { type: string; count: string };
// Basis is the load per system a what-if sizes at: this install's own, or the
// evaluation bench's corporate fleet's.
export type Basis = "install" | "bench";
export type WhatIfDraft = { rows: TypeRow[]; standards: string; drivers: string; basis: Basis };

export const BASIS_OPTIONS: { value: Basis; label: string }[] = [
  { value: "install", label: "This install's load" },
  { value: "bench", label: "The bench's corporate load" },
];
export type WhatIfKey = "systems" | "standards" | "drivers";

export const WHATIF_LABELS: Record<WhatIfKey, string> = { systems: "Systems", standards: "Standards", drivers: "Drivers" };
const ORDER: readonly WhatIfKey[] = ["systems", "standards", "drivers"];

const WHOLE = /^\d+$/;

export function whatIfErrors(d: WhatIfDraft): Partial<Record<WhatIfKey, string>> {
  const e: Partial<Record<WhatIfKey, string>> = {};
  const used = d.rows.filter((r) => r.type || r.count.trim());
  if (used.length === 0) e.systems = "Add at least one system type with a count.";
  else if (used.some((r) => !r.type)) e.systems = "Choose a type for each count.";
  else if (used.some((r) => !WHOLE.test(r.count.trim()))) e.systems = "Each count is a whole number.";
  else if (new Set(used.map((r) => r.type)).size !== used.length) e.systems = "Each type appears once.";
  else if (used.every((r) => Number(r.count) === 0)) e.systems = "Add at least one system.";
  for (const k of ["standards", "drivers"] as const) {
    const v = d[k].trim();
    if (v && !WHOLE.test(v)) e[k] = "A whole number, or leave it empty.";
  }
  return e;
}

export function whatIfProblems(d: WhatIfDraft): FormProblem[] {
  return formProblems(whatIfErrors(d), ORDER, WHATIF_LABELS);
}

// whatIfBody is the size route's body: a field left empty is left out, so the
// server keeps its own default for it.
export function whatIfBody(d: WhatIfDraft): CapacitySizeInputBody {
  const systems_by_type: Record<string, number> = {};
  for (const r of d.rows) if (r.type) systems_by_type[r.type] = Number(r.count.trim());
  const body: CapacitySizeInputBody = { systems_by_type, basis: d.basis };
  if (d.standards.trim()) body.standards = Number(d.standards.trim());
  if (d.drivers.trim()) body.drivers = Number(d.drivers.trim());
  return body;
}

// ---- what is not yet calibrated, in words ----

// A group of figures the unit-cost table has no measurement for: what kind of
// figure (label) and which ones (items), each in plain words.
export type MissingGroup = { label: string; items: string[] };

const ROLE_NAME: Record<string, string> = { server: "Server", database: "Database", outpost: "Outpost" };
const TRANSPORT_NAME: Record<string, string> = {
  http: "HTTP", https: "HTTPS", snmp: "SNMP", ssh: "SSH", tcp: "TCP", telnet: "Telnet",
  tls: "TLS", udp: "UDP", icmp: "ICMP", webhook: "webhook", wss: "WSS",
};
const ENTITY_NAME: Record<string, string> = {
  evaluation_key: "per evaluation key",
  evaluation_key_map_entry: "per evaluation key",
  binding: "per rule binding",
  fingerprint: "per fingerprint",
};
const RETAINED_NAME: Record<string, string> = {
  metric: "per metric sample", metric_sample: "per metric sample",
  property: "per property sample", property_sample: "per property sample",
  trend: "per trend sample", trend_sample: "per trend sample",
  database_growth_per_system: "growth per system",
};

const words = (s: string) => s.replaceAll("_", " ").trim();
const roleName = (r: string) => ROLE_NAME[r] ?? words(r);

// missingGroups turns the server's not-yet-calibrated keys ("ingest",
// "server:ram:driver_task/https/30s", "database:base") into groups a person
// reads: queue costs, server memory, database disk, cores, idle footprint.
// Variants of one figure (a driver task at each cadence) collapse to one
// item. Pure; a key it does not know is kept as it is under "Other".
export function missingGroups(keys: readonly string[] | null | undefined): MissingGroup[] {
  const order = ["Queue costs", "Server memory", "Database disk", "Cores", "Idle footprint", "Other"];
  const items = new Map<string, string[]>();
  const transports: string[] = [];
  const put = (label: string, item: string) => {
    const list = items.get(label) ?? [];
    if (!list.includes(item)) list.push(item);
    items.set(label, list);
  };
  for (const key of keys ?? []) {
    const [role, figure, ...rest] = key.split(":");
    const detail = rest.join(":");
    if (figure === undefined) {
      if (QUEUE_NAME[role]) put("Queue costs", QUEUE_NAME[role]);
      else put("Other", key);
    } else if (figure === "base") {
      put("Idle footprint", roleName(role));
    } else if (figure === "cores") {
      put("Cores", roleName(role));
    } else if (figure === "ram" && !detail) {
      put(`${roleName(role)} memory`, "for everything it holds");
    } else if (figure === "ram") {
      const [entity, transport] = detail.split("/");
      if (entity === "driver_task" && transport) {
        const t = TRANSPORT_NAME[transport] ?? transport;
        if (!transports.includes(t)) transports.push(t);
      } else {
        put(`${roleName(role)} memory`, ENTITY_NAME[entity] ?? `per ${words(entity)}`);
      }
    } else if (figure === "disk") {
      const kind = detail.split("/")[0];
      put(`${roleName(role)} disk`, kind ? (RETAINED_NAME[kind] ?? `per ${words(kind)}`) : "for everything it keeps");
    } else {
      put("Other", key);
    }
  }
  if (transports.length) put("Server memory", `per driver task over ${transports.join(", ")}`);
  const labels = [...items.keys()].sort((a, b) => {
    const ia = order.indexOf(a), ib = order.indexOf(b);
    return (ia < 0 ? order.length - 1 : ia) - (ib < 0 ? order.length - 1 : ib);
  });
  return labels.map((label) => ({ label, items: items.get(label)! }));
}

// costHostsText says which machines the unit costs were measured on and
// whether each is this server's kind, or undefined when none is named.
export function costHostsText(hosts: readonly { name: string; same_as_this_host: boolean }[] | null | undefined): string | undefined {
  const parts = (hosts ?? []).map((h) => `${h.name} (${h.same_as_this_host ? "this server's kind" : "another machine than this server"})`);
  if (!parts.length) return undefined;
  const list = parts.length === 1 ? parts[0] : `${parts.slice(0, -1).join(", ")} and ${parts[parts.length - 1]}`;
  return `Costs measured on ${list}.`;
}

// ---- the deployment that fits, and the disk over time ----

// planText is the deployment the server says brings every queue under its
// target, in one plain sentence.
export function planText(p: CapacityPlanBody): string {
  const servers = p.servers === 1 ? "1 server" : `${fmtCount(p.servers)} servers`;
  const each = p.servers === 1 ? "" : " each";
  let s = `Run ${servers} with ${fmtCount(p.server_cores)} ${p.server_cores === 1 ? "core" : "cores"}${each}`;
  if (p.database_cores > 0) {
    s += `, and a database with ${fmtCount(p.database_cores)} ${p.database_cores === 1 ? "core" : "cores"} and a pool of ${fmtCount(p.database_pool_per_server)} connections per server`;
  }
  return `${s}.`;
}

// gapText names a queue more servers cannot bring under its target, the workers it
// needs, and why.
export function gapText(g: { queue: string; workers_needed: number; workers_now: number; why: string }): string {
  return `${queueName(g.queue)} needs ${fmtCount(g.workers_needed)} workers to run under its target and has ${fmtCount(g.workers_now)}. ${g.why}`;
}

// diskWhen says when a role's disk reaches its figure: once every lane holds
// its full retention. Undefined for a role with no lanes.
export function diskWhen(r: CapacityRoleBody): string | undefined {
  if (!r.disk_full_after_days) return undefined;
  return `after ${fmtCount(r.disk_full_after_days)} days`;
}

// diskNote is the disk figure in full: the lanes and their days, and how
// fast it grows at first. Undefined for a role with no lanes.
export function diskNote(r: CapacityRoleBody): string | undefined {
  const lanes = r.disk_lanes ?? [];
  if (lanes.length === 0 || !r.disk_full_after_days) return undefined;
  const kept = lanes.map((l) => `${l.lane} ${fmtCount(l.days)} days`).join(", ");
  const grows = r.disk_bytes_per_day ? ` It grows about ${fmtBytes(r.disk_bytes_per_day)} a day at first.` : "";
  return `The ${r.role}'s disk once every lane holds its full retention (${kept}), after ${fmtCount(r.disk_full_after_days)} days.${grows}`;
}

// ---- the evaluation pipeline's formula (#3391) ----

const PHASE_NAME: Record<string, string> = {
  event_pass: "the event pass",
  calc_drain: "the calc rules",
  system_pass: "the system pass",
  sweep: "the sweep",
};

// phaseName is a pipeline phase in plain words ("the event pass").
export function phaseName(phase: string): string {
  return PHASE_NAME[phase] ?? phase.replaceAll("_", " ");
}

const MISSING_WHOLE: Record<string, string> = {
  "pipeline:transitions": "how often a rule opens or clears a mark",
  "pipeline:evaluations_by_kind": "the evaluations by rule kind",
  "pipeline:workers": "the pipeline's workers",
  "pipeline:evaluation_rate": "a measured evaluation rate",
};

// pipelineMissingName is a part of the formula the bench has not measured,
// in plain words: "pipeline:event_pass:fixed_ms_per_pass" is "the event
// pass's time a pass", "pipeline:component_event:evaluation_ms" is "a
// component event rule's time an evaluation".
export function pipelineMissingName(key: string): string {
  const whole = MISSING_WHOLE[key];
  if (whole) return whole;
  const [, what = "", figure = ""] = key.split(":");
  if (figure === "fixed_ms_per_pass") return `${phaseName(what)}'s time a pass`;
  if (figure === "evaluation_ms") return `a ${what.replaceAll("_", " ")} rule's time an evaluation`;
  return key.replace(/^pipeline:/, "").replaceAll(/[_:]/g, " ");
}

// fmtMs is worker milliseconds a second, to the precision that reads: a
// cost per system is a fraction of a millisecond.
export function fmtMs(ms: number): string {
  if (ms >= 100) return `${Math.round(ms)} ms`;
  if (ms >= 10) return `${ms.toFixed(1)} ms`;
  if (ms >= 1) return `${ms.toFixed(2)} ms`;
  return `${ms.toPrecision(2)} ms`;
}

// notSplitText says which fixed cost every worker pays: "the event pass, the
// system pass and the sweep".
export function notSplitText(phases: readonly string[] | null | undefined): string {
  const names = (phases ?? []).map(phaseName);
  if (names.length <= 1) return names.join("");
  return `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}
