import { CONNECTION_KINDS, PROTOCOL_LABELS } from "./connections.gen";
import type { Dependencies, Dependency } from "./dependencies";
import { carried, endRecords, groupByEnd, panelRow, type PanelEnd, type Relationship, type SubjectKind } from "./relationships";

// What a component or a system is joined to, as one list (#4036): what manages or
// schedules it, what it is connected to, and what hosts it, from this page's side and
// in both directions. A host link has a read of its own until #3635.
//
// A row is one thing joined in one way. A thing joined in two ways has a row for
// each, and a thing a platform knows by two records is one row holding both.

export type Joined = {
  key: string;
  // The other end; its id is empty where the reader may not open it.
  other: { kind: string; id: string; name: string; label?: string };
  // How the two are joined, read from this page: "managed by", "powered by".
  verb: string;
  // The port it is joined on, from this page: "outlet 1", "on port ge2".
  on: string;
  // How it is joined, as ConnectionIcon draws it: a connection's kind, or "manages",
  // "schedules" or "host"; empty for a record linked to nothing.
  way: string;
  // The port's own name: "1", "ge2".
  port: string;
  // Whether the port it is joined on also gives power.
  poe: boolean;
  // What it means when one of the two goes down, given the name of the other.
  hint?: (other: string) => string;
  // What the connection is: "Network link".
  cable: string;
  // What it carries: "Network, PoE".
  carries: string;
  // Whether this page relies on the other, so the row comes first.
  relies: boolean;
  // The ID a managing component knows the thing by, and what comes through it.
  record: string;
  through: string;
  // A managed or scheduled row: its relationships, for its side panel.
  end?: PanelEnd;
  // A connection: its relationship.
  conn?: Relationship;
  // A host link.
  edge?: Dependency;
};

type Side = "up" | "down";
export type Words = Pick<Joined, "verb" | "on" | "way" | "port" | "poe" | "hint" | "cable" | "carries">;

const capital = (s: string) => s[0]!.toUpperCase() + s.slice(1);

// What each way of being joined means when one of the two goes down. need is the one that
// needs the other, feed the one it needs, at its port where the connection names one. A kind
// with nothing to say of an outage has no words. They are held to the catalog and the defined
// causes by a test.
type Outage = (need: string, feed: string, port: string) => string;
const NO_SIGNAL: Outage = (need, feed) =>
  `${capital(feed)} sends ${need} its picture or sound. If ${feed} stops answering, it is shown as the cause when ${need} has no signal. Checks on ${need} go on.`;
const OUTAGES: Record<string, Outage> = {
  host: (need, feed) => `${capital(need)} runs on ${feed}, so a restart of ${feed} takes it down too. If ${feed} stops answering, it is shown as the cause when ${need} does too.`,
  "power-cord": (need, feed, port) => `${capital(need)} gets its power from ${port ? `${port} of ` : ""}${feed}. If ${port ? `the outlet is switched off or ` : ""}${feed} stops answering, that is shown as the cause when ${need} stops answering.`,
  "network-link": (need, feed, port) =>
    `${capital(need)} gets its network from ${port ? `${port} of ` : ""}${feed}. If ${port ? "the port goes down or " : ""}${feed} stops answering, that is shown as the cause when ${need} stops answering. While ${feed} does not answer, checks on ${need} from the same outpost pause.`,
  "hdmi-cable": NO_SIGNAL,
  "speaker-wire": NO_SIGNAL,
};

// What the page of the one fed from adds, for a kind whose port alarm is explained by what
// is plugged into it (the connected-component-down rule).
const DARK_PORT: Record<string, (need: string) => string> = {
  "network-link": (need) => ` If something else takes ${need} down, such as lost power, it is shown as the cause of the dark port too.`,
};

const kindOf = (name: string | undefined) => CONNECTION_KINDS.find((k) => k.name === name);

// joinedBy is how a way of being joined reads from one side, in the catalog's words for
// it: "powered by, outlet 3" on the display, "powers, from outlet 3" on the PDU.
export function joinedBy(kind: string | undefined, side: Side, port?: string, protocols: string[] = []): Words {
  const k = kindOf(kind);
  const at = port ? `${k?.portWord ?? "port"} ${port}` : "";
  const says = OUTAGES[kind ?? ""];
  const hint = says && ((other: string) => (side === "up" ? says("this component", other, at) : says(other, "this component", at) + ((at && DARK_PORT[kind ?? ""]?.(other)) || "")));
  const way = { way: kind ?? "", port: port ?? "", poe: protocols.includes("poe") };
  if (kind === "host") return { ...way, verb: side === "up" ? "hosted by" : "hosts", on: "", port: "", hint, cable: "", carries: "" };
  const own = k?.portWord === "outlet" ? "from" : "on";
  return {
    ...way,
    verb: (side === "up" ? k?.downstreamVerb : k?.upstreamVerb) ?? "connected to",
    on: at && side === "down" ? `${own} ${at}` : at,
    hint,
    cable: k ? k.label : (kind ?? ""),
    carries: protocols.map((p) => PROTOCOL_LABELS[p] ?? p).join(", "),
  };
}

// "powered by, outlet 1".
export const joinedWords = (row: Pick<Joined, "verb" | "on">): string => (row.on ? `${row.verb}, ${row.on}` : row.verb);

// "Powered by pdu-1, outlet 3".
export const joinedSentence = (row: Pick<Joined, "verb" | "on">, label: string): string => {
  const said = `${row.verb} ${label}${row.on ? `, ${row.on}` : ""}`;
  return capital(said);
};

// What a connection is and what it carries: "Network link: Network, PoE".
export const connectionWords = (row: Pick<Joined, "cable" | "carries">): string => (row.carries ? `${row.cable}: ${row.carries}` : row.cable);

// A row in full, for its icon's tip and a screen reader: "Powers Main Display 1, from
// outlet 1. Power cord: AC power".
export const fullWords = (row: Pick<Joined, "verb" | "on" | "cable" | "carries">, label: string): string =>
  [joinedSentence(row, label), connectionWords(row)].filter(Boolean).join(". ");

// What ending a connection changes, from the one fed to the one that feeds it. another is
// whether something else still joins the two and explains the same outage.
export function endingWords(kind: string | undefined, port: string | undefined, feed: string, need: string, another: boolean): string {
  const { verb, on, hint } = joinedBy(kind, "up", port);
  const gone = `${need} will no longer be shown as ${verb} ${feed}${on ? `, ${on}` : ""}.`;
  if (!hint || another) return gone;
  return `${gone} If ${feed} goes down, it will no longer be given as the cause when ${need} ${OUTAGES[kind!] === NO_SIGNAL ? "has no signal" : "does too"}.`;
}

// at keys a closed end, which has no id and whose name another may share.
const hostRow = (d: Dependency, side: Side, at: number): Joined => ({
  key: `${side}:host:${(side === "up" ? d.upstream_id : d.component_id) || `closed-${at}`}`,
  other: side === "up"
    ? { kind: "component", id: d.upstream_id ?? "", name: d.upstream, label: d.upstream_label }
    : { kind: "component", id: d.component_id ?? "", name: d.component, label: d.component_label },
  ...joinedBy(d.kind, side),
  relies: side === "up",
  record: "",
  through: "",
  edge: d,
});

function connectionRow(r: Relationship, kind: SubjectKind, subjectId: string): Joined {
  const row = panelRow(r, kind, subjectId);
  const side = row.side === "downstream" ? "up" : "down";
  return {
    key: `connection:${r.id}`,
    other: row.other,
    ...joinedBy(r.kind, side, r.upstream_port, (r.carries ?? []).map((c) => c.protocol)),
    relies: side === "up",
    record: "",
    through: "",
    conn: r,
  };
}

// joinRows is every row, from whichever of the two reads has answered: one that
// failed, or is still out, leaves out its own rows and nothing else.
export function joinRows(kind: SubjectKind, subjectId: string, relationships: Relationship[] | undefined, dependencies: Dependencies | undefined): Joined[] {
  const all = relationships ?? [];
  const rows = all.filter((r) => r.type !== "connection").map((r) => panelRow(r, kind, subjectId));
  const managed = [...new Set(rows.map((r) => r.rel.type))].flatMap((type) =>
    groupByEnd(rows.filter((r) => r.rel.type === type)).map(
      (end): Joined => ({
        key: `${type}:${end.key}`,
        other: end.other,
        verb: end.rows[0]!.verb,
        on: "",
        way: end.rows[0]!.rel.type,
        port: "",
        poe: false,
        cable: "",
        carries: "",
        relies: end.side === "downstream",
        record: endRecords(end).join(", "),
        through: carried(end.rows.map((r) => r.rel)),
        end,
      }),
    ),
  );
  return [
    ...managed,
    ...all.filter((r) => r.type === "connection").map((r) => connectionRow(r, kind, subjectId)),
    ...(dependencies?.upstreams ?? []).map((d, i) => hostRow(d, "up", i)),
    ...(dependencies?.dependents ?? []).map((d, i) => hostRow(d, "down", i)),
  ];
}
