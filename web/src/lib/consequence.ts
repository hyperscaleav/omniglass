import type { AlarmRootBody, FleetHealthOutputBody } from "../api/api.gen";

// Dependency correlation in the console (#3102, ADR-2895): a consequence of
// an upstream's outage names its root alarm, the fleet queue groups
// consequences under their root, and an owner pulled down only by
// consequences reads impacted by the root. Pure words and grouping; the
// server decides what is a consequence and names a root only within the
// reader's component read (a root it cannot open arrives absent).

export type AlarmRoot = AlarmRootBody;

// QueueAlarm is the slice of an alarm row the grouping reads.
export type QueueAlarm = {
  id: string;
  component: string;
  component_id: string;
  severity: string;
  message: string;
  raised_at: string;
  consequential?: boolean;
  root_alarm?: AlarmRoot;
};

// RootGroup is one root and the consequences grouped under it. A root on the
// page is root; a consequence whose root is off the page (another page, or
// cleared) gathers under header, the root as its consequences name it; one
// whose root the reader cannot open gathers under a null header.
export type RootGroup<A extends QueueAlarm> = { root: A | null; header: AlarmRoot | null; children: A[] };

// groupByRoot keeps the queue's own order for the roots and, under each, for
// its consequences; groups whose root is not on the page follow every root,
// in the order their first consequence came.
export function groupByRoot<A extends QueueAlarm>(alarms: A[]): RootGroup<A>[] {
  const roots: RootGroup<A>[] = [];
  const byRoot = new Map<string, RootGroup<A>>();
  for (const a of alarms) {
    if (a.consequential) continue;
    const g: RootGroup<A> = { root: a, header: null, children: [] };
    roots.push(g);
    byRoot.set(a.id, g);
  }
  const orphans: RootGroup<A>[] = [];
  const orphanBy = new Map<string, RootGroup<A>>();
  for (const a of alarms) {
    if (!a.consequential) continue;
    const id = a.root_alarm?.id ?? "";
    const home = id ? byRoot.get(id) : undefined;
    if (home) {
      home.children.push(a);
      continue;
    }
    let g = orphanBy.get(id);
    if (!g) {
      g = { root: null, header: a.root_alarm ?? null, children: [] };
      orphanBy.set(id, g);
      orphans.push(g);
    }
    g.children.push(a);
  }
  return [...roots, ...orphans];
}

// rootWords is a consequence's explanation: the upstream that is down and
// since when, or only that it is upstream when the reader cannot open it.
// A system's own alarm as the root (a routing mismatch explaining the
// no-picture it causes, #3209) has no component: it reads as what it says.
export function rootWords(root: AlarmRoot | undefined | null, time: (iso: string) => string): string {
  if (!root) return "upstream outage";
  if (!root.component) return `${root.message || "the system's alarm"}${root.raised_at ? ` since ${time(root.raised_at)}` : ""}`;
  return `upstream ${root.component}${rootSuffix(root, time)}`;
}

// rootSuffix is what follows the root's component: what its alarm says (a
// port's "Port link down", a switch's "Reachability lost") and since when,
// so a root that is not a whole outage is not called down.
export function rootSuffix(root: AlarmRoot, time: (iso: string) => string): string {
  const what = root.message ? `: ${root.message}` : " down";
  return root.raised_at ? `${what} since ${time(root.raised_at)}` : what;
}

// HealthRoot is the far end of a system's health: the alarm the server names as
// the root, read as a lead ("caused by", "impacted by") and what it is on. The
// page of that component or child system is linked; "words" is a root with
// nothing to open.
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
  if (root.component_id) return { lead, kind: "component", id: root.component_id, name: root.component };
  // An alarm on a child system names no component: the member it is open on is
  // the system to open.
  const child = (h.members ?? []).find((m) => m.kind === "system" && (m.alarms ?? []).some((a) => a.id === root.id));
  if (child) return { lead, kind: "system", id: child.id, name: child.name };
  return impacted ? { lead, kind: "words", name: root.message || "an upstream outage" } : null;
}
