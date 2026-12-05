import type { AlarmRootBody } from "../api/api.gen";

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

// impactedWords is what a health header adds when the owner is impacted:
// "impacted by <root>", null for a healthy or own health.
export function impactedWords(h: { health?: string; cause?: string; root_alarm?: AlarmRoot } | null | undefined): string | null {
  if (!h || h.cause !== "impacted" || !h.health || h.health === "healthy") return null;
  return h.root_alarm ? `impacted by ${h.root_alarm.component}` : "impacted by an upstream outage";
}
