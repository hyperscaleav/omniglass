import { api } from "../api/client";
import type { CapacityBody, CapacityQueueBody, CapacitySizeInputBody } from "../api/api.gen";
import { describeError, fmtCount } from "./format";
import { formProblems, type FormProblem } from "./form_problems";

// The capacity page's data layer (#3281): the live read of every measured queue
// and the what-if over volumes you name. Both return one shape, so the page
// renders the same layout for each. The page computes nothing: utilization,
// headroom, the bottleneck, the ceiling and the scale action are the server's.

export type Capacity = CapacityBody;
export type CapacityQueue = CapacityQueueBody;

export const CAPACITY_KEY = ["platform-capacity"] as const;

export async function capacityView(): Promise<Capacity> {
  const { data, error } = await api.GET("/platform/capacity");
  if (error) throw error;
  return data as Capacity;
}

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

// The tone is the model's own 80 percent scale point (the forecast alarm's default).
export function toneOf(ratio: number): Tone {
  if (ratio >= 1) return "full";
  if (ratio >= 0.8) return "near";
  return "ok";
}

export function fmtRate(n: number): string {
  if (n >= 100) return fmtCount(Math.round(n));
  if (n >= 10) return n.toFixed(1);
  return n.toFixed(2);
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
  outbox: "Outbox",
  database_pool: "Database pool",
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

export type RoleFigure = "cores" | "ram" | "disk";

const ROLE_QUEUES: Record<string, readonly string[]> = {
  server: ["ingest", "evaluation", "calc_tick"],
  database: ["database_pool"],
};

// uncalibratedFigures says which of a role's figures lean on a missing unit
// cost, read from the server's not-yet-calibrated names: "<role>:ram...",
// "<role>:disk...", "<role>:cores", "<role>:base" (which feeds memory and disk),
// and the queue names that drive the server and database cores.
export function uncalibratedFigures(role: string, missing: readonly string[] | null | undefined): Set<RoleFigure> {
  const out = new Set<RoleFigure>();
  for (const n of missing ?? []) {
    if (n === `${role}:cores` || ROLE_QUEUES[role]?.includes(n)) out.add("cores");
    else if (n.startsWith(`${role}:ram`)) out.add("ram");
    else if (n.startsWith(`${role}:disk`)) out.add("disk");
    else if (n === `${role}:base`) {
      out.add("ram");
      out.add("disk");
    }
  }
  return out;
}

const QUEUE_TIP: Record<string, string> = {
  ingest: "Counts samples landing in storage; bounded by the ingest slots and the database's write rate.",
  evaluation: "Counts rule evaluations run on new samples; bounded by the evaluator workers and the server's cores.",
  calc_tick: "Counts calc rules recomputed on each tick; bounded by how long a tick takes against its interval.",
  outbox: "Counts queued notifications waiting to be delivered; bounded by the outbox workers.",
  database_pool: "Counts database connections in use; bounded by the pool's maximum size.",
};

export function queueTip(queue: string): string {
  if (queue.startsWith(KIND_PREFIX)) return `Counts evaluations of ${queue.slice(KIND_PREFIX.length)} rules; bounded by the evaluator workers.`;
  return QUEUE_TIP[queue] ?? "Counts the work waiting on this pool; bounded by its workers.";
}

// ---- the what-if form ----

export type TypeRow = { type: string; count: string };
export type WhatIfDraft = { rows: TypeRow[]; standards: string; drivers: string };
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
  const body: CapacitySizeInputBody = { systems_by_type };
  if (d.standards.trim()) body.standards = Number(d.standards.trim());
  if (d.drivers.trim()) body.drivers = Number(d.drivers.trim());
  return body;
}
