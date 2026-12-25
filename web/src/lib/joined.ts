import type { Dependencies, Dependency, DependencyKind } from "./dependencies";
import { carried, endRecords, groupByEnd, panelRow, type PanelEnd, type Relationship, type SubjectKind } from "./relationships";

// What a component or a system is joined to, as one list (#4036). A dependency
// is a relationship: power, host, path and signal sit beside manages and
// schedules, from this page's side and in both directions. The API keeps the two
// in reads of their own until they are one model (#3752), so this joins them.
//
// A row is one thing joined in one way. A thing joined in two ways has a row for
// each, and a thing a platform knows by two records is one row holding both.

export type Joined = {
  key: string;
  other: { kind: string; id: string; name: string; label?: string };
  // How the two are joined, read from this page: "managed by", "power from".
  verb: string;
  // The outlet, the port or the role it is joined on: "outlet 1".
  on: string;
  // What a dependency means when one of the two goes down.
  hint?: string;
  // Whether this page relies on the other, so the row comes first.
  relies: boolean;
  // The ID a managing component knows the thing by, and what comes through it.
  record: string;
  through: string;
  // A managed or scheduled row: its relationships, for its side panel.
  end?: PanelEnd;
  // A dependency: its edge.
  edge?: Dependency;
};

// The words for a dependency, from the end that needs the other (up) and from the
// end that is needed (down), each with what it means when one of them goes down.
// Each keeps the API's kind in it.
type Side = { verb: string; hint: string };
export const DEPENDENCY_WORDS: Record<DependencyKind, { up: Side; down: Side }> = {
  power: {
    up: { verb: "power from", hint: "It powers this component, from that outlet. When both stop answering, it is named as the cause." },
    down: { verb: "power to", hint: "This component powers it, from that outlet. When both stop answering, this one is named as the cause." },
  },
  host: {
    up: { verb: "hosted by", hint: "This component runs on it, so a restart there takes this one down too." },
    down: { verb: "hosts", hint: "It runs on this component, so a restart here takes it down too." },
  },
  path: {
    up: { verb: "path through", hint: "This component is reached through it, at that port. While it does not answer, this one waits, and a port that is down explains why this one is dark." },
    down: { verb: "path for", hint: "It is reached through this component, at that port. While this one does not answer, it waits, and a port that is down explains why it is dark." },
  },
  signal: {
    up: { verb: "signal from", hint: "This component needs what it sends. This one is still polled, and when it has no signal because the other does not answer, the other is named as the cause." },
    down: { verb: "signal to", hint: "It needs what this component sends. It is still polled, and when it has no signal because this one does not answer, this one is named as the cause." },
  },
};
export const DEPENDENCY_KINDS = Object.keys(DEPENDENCY_WORDS) as DependencyKind[];

// What an edge is joined on: a power edge's outlet, a path edge's port, a signal
// edge's role.
export const joinedOn = (d: { outlet?: string; port?: string; role?: string }): string =>
  d.outlet ? `outlet ${d.outlet}` : d.port ? `port ${d.port}` : (d.role ?? "");

// "power from, outlet 1".
export const joinedWords = (row: Pick<Joined, "verb" | "on">): string => (row.on ? `${row.verb}, ${row.on}` : row.verb);

const edgeRow = (d: Dependency, side: "up" | "down"): Joined => ({
  key: `${side}:${d.kind}:${side === "up" ? d.upstream_id : d.component_id}`,
  other: side === "up" ? { kind: "component", id: d.upstream_id, name: d.upstream } : { kind: "component", id: d.component_id, name: d.component },
  verb: DEPENDENCY_WORDS[d.kind][side].verb,
  hint: DEPENDENCY_WORDS[d.kind][side].hint,
  on: joinedOn(d),
  relies: side === "up",
  record: "",
  through: "",
  edge: d,
});

// joinRows is every row, from whichever of the two reads has answered: one that
// failed, or is still out, leaves out its own rows and nothing else.
export function joinRows(kind: SubjectKind, subjectId: string, relationships: Relationship[] | undefined, dependencies: Dependencies | undefined): Joined[] {
  const rows = (relationships ?? []).map((r) => panelRow(r, kind, subjectId));
  const managed = [...new Set(rows.map((r) => r.rel.type))].flatMap((type) =>
    groupByEnd(rows.filter((r) => r.rel.type === type)).map(
      (end): Joined => ({
        key: `${type}:${end.key}`,
        other: end.other,
        verb: end.rows[0]!.verb,
        on: "",
        relies: end.side === "downstream",
        record: endRecords(end).join(", "),
        through: carried(end.rows.map((r) => r.rel)),
        end,
      }),
    ),
  );
  return [
    ...managed,
    ...(dependencies?.upstreams ?? []).map((d) => edgeRow(d, "up")),
    ...(dependencies?.dependents ?? []).map((d) => edgeRow(d, "down")),
  ];
}

// joinedCounts is how many rows each of the card's lists has, for the counts on
// the Overview and on the card's own tabs, which are then the same.
export const joinedCounts = (rows: Joined[]): { systems: number; components: number } => ({
  systems: rows.filter((r) => r.other.kind === "system").length,
  components: rows.filter((r) => r.other.kind !== "system").length,
});

// A row as the table shows it.
export type ListedRow = Joined & { label: string; where: string; health?: string };

const byText = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });

// orderRows puts what this page relies on first, then the rest, by name in each;
// two that read the same go by where they are, and two rows of one thing by how
// they are joined.
export function orderRows<T extends ListedRow>(rows: T[]): T[] {
  return [...rows].sort(
    (a, b) =>
      Number(b.relies) - Number(a.relies) ||
      byText.compare(a.label, b.label) ||
      byText.compare(a.where, b.where) ||
      byText.compare(a.other.name, b.other.name) ||
      byText.compare(joinedWords(a), joinedWords(b)),
  );
}

// rowHas is the search: the text is looked for in the other end's name, label and
// place, in the records, and in the words for how they are joined.
export function rowHas(row: ListedRow, text: string): boolean {
  const t = text.trim().toLowerCase();
  return !t || [row.label, row.other.name, row.where, row.record, joinedWords(row)].some((s) => s.toLowerCase().includes(t));
}
