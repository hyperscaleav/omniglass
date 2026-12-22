import type { AlarmRootBody, FleetHealthOutputBody } from "../api/api.gen";

// One alarm causing others, in the console (#3102, ADR-2895): an alarm the
// server marks caused names the alarm that caused it, every list folds
// what an alarm caused under it (#3671), and an owner pulled down only by
// such alarms reads impacted by the cause. Pure words and grouping; the server
// decides what caused what. A cause on a component the reader may not open
// arrives by its component's name and label alone, with no id (ADR-3869), so
// it reads as plain words and links nowhere.

export type AlarmRoot = AlarmRootBody;

// CauseGroup is one alarm and the alarms in the same list it caused.
export type CauseGroup<A> = { alarm: A; caused: A[] };

type Caused = { id: string; caused: boolean; root: Partial<Pick<AlarmRoot, "id">> | null; clearedAt?: string | null };

// groupByCause gathers a list into its causes, each with what it caused, all in
// the list's own order. An alarm whose cause is not in the list (filtered out,
// on another page, or one the reader cannot open) is a group of its own, so
// every alarm is either listed or counted, never neither. So is an open alarm
// whose cause has cleared: a fold never hides open work under something that is
// over. strays "last" puts
// those after the rest: in a storm whose cause is not loaded, they would
// otherwise bury every alarm that stands on its own.
export function groupByCause<A extends Caused>(alarms: readonly A[], strays: "in place" | "last" = "in place"): CauseGroup<A>[] {
  const at = new Map(alarms.map((a, i) => [a.id, i] as const));
  const causeOf = (a: A): A | undefined => {
    const i = a.caused && a.root?.id && a.root.id !== a.id ? at.get(a.root.id) : undefined;
    const cause = i === undefined ? undefined : alarms[i];
    return cause?.clearedAt && !a.clearedAt ? undefined : cause;
  };
  // The first cause in the chain that is in the list. Alarms that name each
  // other have none, so the one listed first stands for them.
  const top = (a: A): A => {
    const path = [a];
    for (let up = causeOf(a); up; up = causeOf(up)) {
      const loop = path.indexOf(up);
      if (loop >= 0) return path.slice(loop).reduce((x, y) => (at.get(x.id)! <= at.get(y.id)! ? x : y));
      path.push(up);
    }
    return path[path.length - 1];
  };
  const groups = new Map<string, CauseGroup<A>>();
  for (const a of alarms) if (top(a) === a) groups.set(a.id, { alarm: a, caused: [] });
  for (const a of alarms) {
    const t = top(a);
    if (t !== a) groups.get(t.id)!.caused.push(a);
  }
  const all = [...groups.values()];
  if (strays === "in place") return all;
  const stray = (g: CauseGroup<A>) => g.alarm.caused;
  return [...all.filter((g) => !stray(g)), ...all.filter(stray)];
}

// HealthRoot is the far end of a system's health: the alarm the server names as
// the root, read as a lead ("caused by", "impacted by") and what it is on. The
// page of that component or child system is linked; "words" is a root with
// nothing to open: one the reader may not open reads as its component's name.
export type HealthRoot = { lead: "caused by" | "impacted by"; name: string } & ({ kind: "component" | "system"; id: string } | { kind: "words" });

type RootReport = Pick<FleetHealthOutputBody, "health"> & Partial<Pick<FleetHealthOutputBody, "owner_kind" | "cause" | "root_alarm" | "members" | "alarms">>;

// healthRoot is what a health header adds beside the reason: "impacted by
// <root>" when an upstream's outage explains all of it (#3102), and on a
// system "caused by <root>" for its own (#3645). Null when the health is fine,
// and when the root is the owner's own alarm, which the reason already reads.
export function healthRoot(h: RootReport | null | undefined): HealthRoot | null {
  if (!h?.health || h.health === "healthy") return null;
  const impacted = h.cause === "impacted";
  if (!impacted && h.owner_kind !== "system") return null;
  const lead = impacted ? "impacted by" : "caused by";
  const root = h.root_alarm;
  if (!root) return impacted ? { lead, kind: "words", name: "an upstream outage" } : null;
  if (!root.id) return root.component ? { lead, kind: "words", name: root.component_label || root.component } : null;
  if (root.component_id) return { lead, kind: "component", id: root.component_id, name: root.component_label || root.component };
  // An alarm on a child system names no component: the member it is open on is
  // the system to open.
  const child = (h.members ?? []).find((m) => m.kind === "system" && (m.alarms ?? []).some((a) => a.id === root.id));
  if (child) return { lead, kind: "system", id: child.id, name: child.name };
  return impacted ? { lead, kind: "words", name: root.message || "an upstream outage" } : null;
}
