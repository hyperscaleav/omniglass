import { api } from "../api/client";
import type { ListPortsOutputBody, PortBody, PortEndBody, PortRowBody, PortValueBody } from "../api/api.gen";
import { query } from "@solidjs/router";
import { entityLabel } from "./entities";

// A component's ports (#3808): each row of a table its driver declares as
// ports (a switch's ports, a PDU's outlets), named by the instance its data
// is reported under, with every value reported there, the rows its driver
// maps to it (an LLDP neighbor, a learned address) and what is plugged in.
// Nothing is stored for a port: the server reads it from what the device
// reports. This file reads it and shapes the Ports card; the card draws it.

export type Port = PortBody;
export type PortValue = PortValueBody;
export type PortRow = PortRowBody;
export type PortEnd = PortEndBody;

export async function listPorts(component: string): Promise<ListPortsOutputBody> {
  const { data, error } = await api.GET("/components/{name}/ports", { params: { path: { name: component } } });
  if (error) throw error;
  return data as ListPortsOutputBody;
}

export const portsQuery = query(listPorts, "component-ports");

// A Ports card column. The port's name and its type are always there; the
// rest come from what the ports report.
export type PortColumn =
  | { id: "port"; kind: "port"; label: string }
  | { id: "type"; kind: "type"; label: string }
  | { id: "state"; kind: "state"; label: string }
  | { id: string; kind: "value"; key: string; label: string; unit?: string }
  | { id: string; kind: "rows"; row: string; label: string }
  | { id: "plugged"; kind: "plugged"; label: string };

// portColumns is the card's columns: a column only where some port has
// something to put in it, so a column empty for every row never shows. The
// state is the port's own column (the value its first protocol's fact is
// reported under); plugged in comes next, what an operator looks for first;
// then every other value is a column in the order the ports report them, and
// each kind of mapped row (neighbor, address) is a column.
export function portColumns(ports: Port[]): PortColumn[] {
  if (ports.length === 0) return [];
  const cols: PortColumn[] = [
    { id: "port", kind: "port", label: ports.every((p) => p.row === ports[0].row) && ports[0].row ? capital(ports[0].row) : "Port" },
    { id: "type", kind: "type", label: "Type" },
  ];
  const states = new Set(ports.map((p) => p.state_key).filter((k): k is string => !!k));
  if (ports.some((p) => p.state_key && valueOf(p, p.state_key) !== undefined)) {
    cols.push({ id: "state", kind: "state", label: "State" });
  }
  if (ports.some((p) => (p.plugged_in ?? []).length > 0 || (p.unopened ?? []).length > 0)) cols.push({ id: "plugged", kind: "plugged", label: "Plugged in" });
  const seen = new Set<string>();
  for (const p of ports) {
    for (const v of p.values ?? []) {
      if (seen.has(v.key) || states.has(v.key) || v.lookup) continue;
      seen.add(v.key);
      cols.push({ id: `value:${v.key}`, kind: "value", key: v.key, label: keyLabel(v), unit: v.unit });
    }
  }
  const nouns = new Set<string>();
  for (const p of ports) for (const r of p.rows ?? []) nouns.add(r.row);
  for (const n of nouns) cols.push({ id: `rows:${n}`, kind: "rows", row: n, label: capital(n) });
  return cols;
}

// valueOf is the port's latest value of a key, undefined when it reports none.
export function valueOf(p: Port, key: string): PortValue | undefined {
  return (p.values ?? []).find((v) => v.key === key);
}

// rowsOf is the port's mapped rows of one kind.
export function rowsOf(p: Port, row: string): PortRow[] {
  return (p.rows ?? []).filter((r) => r.row === row);
}

export type StateTone = "good" | "bad" | "plain";

// stateTone reads a port's state: up or on is good, down or off is bad,
// anything else (testing, a number) is plain.
export function stateTone(v: unknown): StateTone {
  if (v === true) return "good";
  if (v === false) return "bad";
  if (typeof v !== "string") return "plain";
  const s = v.trim().toLowerCase();
  if (s === "up" || s === "on" || s === "true") return "good";
  if (s === "down" || s === "off" || s === "false") return "bad";
  return "plain";
}

// rowsText is what a mapped-row cell reads: one row as its first value of
// its own (an LLDP neighbor's name; the rest are in the cell's tooltip), and
// as a count (1 address, 3 addresses) when there are more, or when the row
// has nothing of its own to say. A row value that only repeats one of the
// port's own values is left out: a learned address names its port by the
// index the port already reports.
export function rowsText(rows: PortRow[], port: Port): string {
  if (rows.length === 0) return "";
  const count = `${rows.length} ${rows.length === 1 ? rows[0].row : plural(rows[0].row)}`;
  if (rows.length > 1) return count;
  const own = new Set((port.values ?? []).map((v) => text(v.value)));
  const vals = (rows[0].values ?? []).map((v) => text(v.value)).filter((t) => t !== "" && !own.has(t));
  return vals[0] ?? count;
}

// middleText fits a long name in max characters by keeping its start and its
// end with an ellipsis between: names in a fleet often share a long start
// (hq-divisible-conference-1-) and differ only at the end (video-bar-1).
export function middleText(s: string, max: number): string {
  if (s.length <= max) return s;
  const keep = max - 1;
  const tail = Math.ceil(keep / 2);
  return `${s.slice(0, keep - tail)}…${s.slice(s.length - tail)}`;
}

// endText names a plugged-in component: by its label, or its name when it
// has none. Two on one card with the same label are told apart by their
// system, or by their names when the system does not tell them apart.
export function endText(ports: Port[]): (e: PortEnd) => string {
  const byLabel = new Map<string, PortEnd[]>();
  for (const p of ports) {
    for (const e of p.plugged_in ?? []) {
      const l = entityLabel(e);
      byLabel.set(l, [...(byLabel.get(l) ?? []), e]);
    }
  }
  return (e) => {
    const l = entityLabel(e);
    const same = (byLabel.get(l) ?? []).filter((o) => o.name !== e.name);
    if (same.length === 0) return l;
    const systemTells = e.system_label !== "" && same.every((o) => o.system_label !== e.system_label);
    return `${l} (${systemTells ? e.system_label : e.name})`;
  };
}

// keyLabel is how a value's key reads: its label, else the key itself.
export function keyLabel(v: PortValue): string {
  return entityLabel({ name: v.key, label: v.label });
}

function text(v: unknown): string {
  if (v === null || v === undefined) return "";
  return typeof v === "string" ? v : JSON.stringify(v);
}

function capital(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

function plural(noun: string): string {
  return /(s|x|ch|sh)$/.test(noun) ? `${noun}es` : `${noun}s`;
}
