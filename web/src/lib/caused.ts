import type { AlarmRootBody } from "../api/api.gen";

// One alarm causing others, in the console (#3102, ADR-2895): an alarm the
// server marks caused names the alarm that caused it, every list folds
// what an alarm caused under it (#3671), and an owner pulled down only by
// such alarms is explained by the cause. Pure grouping; the server
// decides what caused what. A cause on a component the reader may not open
// arrives by its component's name and label alone, with no id (ADR-3869), so
// it reads as plain words and links nowhere. A page's header says none of this
// (#4050): the Alarms card names the cause on the alarm's row.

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
