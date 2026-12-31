import { api } from "../api/client";
import type { CommandBody } from "../api/api.gen";
import type { Endpoint } from "./endpoints";
import type { Driver } from "./drivers";
import { LEAF_POLL_MS } from "./component_leaf";
import { query } from "@solidjs/router";
import { keyPrefix } from "./read";
import { TOO_LARGE, tooLarge } from "./whole_number";

// The commands data layer (#1155): thin typed wrappers over the generated
// client, plus the pure derivations the commands panel renders. A COMMAND is
// what a component was told: the issue records it, an outpost takes it from its
// queue and actuates it over an endpoint, the component answers, and the
// command settles from that reply or from the next observation of what it set
// (a fire-and-forget one, from its outpost's execution report), or fails, or times
// out when its window closes on no evidence. Every
// field read here is the API's (status, phase, the evidence and the reason);
// the words and the steps are derived from them, never invented.

export type Command = CommandBody;

export const COMPONENT_COMMANDS_PREFIX = "component-commands";

// While a command is in flight its row moves within a second (a reply settles
// it inside its outpost's cycle), so the history polls quickly; at rest it polls
// on the component view's cadence.
export const COMMANDS_IN_FLIGHT_POLL_MS = 1_000;
export const COMMANDS_IDLE_POLL_MS = LEAF_POLL_MS;

export async function componentCommands(name: string): Promise<Command[]> {
  const { data, error } = await api.GET("/components/{name}/commands", { params: { path: { name }, query: { limit: 50 } } });
  if (error) throw error;
  return (data?.commands ?? []) as Command[];
}

export const componentCommandsQuery = query(componentCommands, COMPONENT_COMMANDS_PREFIX);

export async function getCommand(name: string, id: number): Promise<Command> {
  const { data, error } = await api.GET("/components/{name}/commands/{id}", { params: { path: { name, id } } });
  if (error) throw error;
  return data as Command;
}

export const commandQuery = query(getCommand, `${COMPONENT_COMMANDS_PREFIX}/one`);

// componentCommandsKeys is every read of one component's commands (the list
// and each command), for revalidate.
export const componentCommandsKeys = (name: string): string[] => [keyPrefix(componentCommandsQuery, name), keyPrefix(commandQuery, name)];

export type IssueCommand = { command_type: string; value?: unknown; params?: Record<string, unknown> };

export async function issueCommand(name: string, body: IssueCommand): Promise<Command> {
  const { data, error } = await api.POST("/components/{name}/commands:issue", { params: { path: { name } }, body });
  if (error) throw error;
  return data as Command;
}

// A command is in flight until its status is terminal.
export const inFlight = (c: Pick<Command, "status">) => c.status === "issued";

// The poll a command list needs: quick while any of it is in flight.
export function commandsPollMs(cmds: readonly Pick<Command, "status">[] | undefined): number {
  return (cmds ?? []).some(inFlight) ? COMMANDS_IN_FLIGHT_POLL_MS : COMMANDS_IDLE_POLL_MS;
}

export const PHASE_WORDS: Record<Command["phase"], string> = {
  queued: "queued",
  delivered: "delivered",
  "awaiting-reply": "awaiting reply",
  "awaiting-observation": "awaiting observation",
  settled: "settled",
  failed: "failed",
  "timed-out": "timed out",
  "sent-not-confirmed": "sent, not confirmed",
};

// A phase's pill: in flight reads as work in progress (info), settled as
// healthy, failed as an error, timed out and sent, not confirmed as warnings
// (no evidence either way, which is not the same as a contrary answer).
export function phaseBadge(phase: Command["phase"]): string {
  switch (phase) {
    case "settled":
      return "badge-healthy";
    case "failed":
      return "badge-soft badge-error";
    case "timed-out":
    case "sent-not-confirmed":
      return "badge-soft badge-warning";
    default:
      return "badge-soft badge-info";
  }
}

// The value a command set, as text: a JSON string by its text, anything else
// as its JSON; empty for a fire-and-forget command.
export function intendedText(c: Pick<Command, "intended">): string {
  const v = c.intended as unknown;
  if (v === undefined || v === null) return "";
  return typeof v === "string" ? v : JSON.stringify(v);
}

// cycledAt is the outlet or port a power cycle was sent to (#3753), "outlet 4",
// which the server took from the power connection: "the outlet" where the
// reader may not open the PDU, which is when the server leaves the number out
// (ADR-4472). Empty for any other command: one of those names sent through no
// connection is an install's own type.
type Cycled = Pick<Command, "params" | "via"> & { command_type?: string };
function cycledAt(c: Cycled): string {
  const supplied = c.via?.relationship_type === "connection";
  const word = !supplied ? "" : c.command_type === "power-cycle" ? "outlet" : c.command_type === "poe-cycle" ? "port" : "";
  const at = word ? ((c.params ?? {}) as Record<string, unknown>)[word] : undefined;
  if (!word) return "";
  return at === undefined || at === null ? `the ${word}` : `${word} ${String(at)}`;
}

// askedText is what an operator asked of a command whose type carries its
// value in a param (a value_param, with or without a value_map): that param's
// value as given, then the instance param's by the row noun of the table it
// names ("reboot, outlet 1"), so a reboot reads as the power cycle it was and
// not as its intended value, "on" (the architect's ruling of 2026-11-30 on
// #2915). noun is the target's row noun, the instance param's name standing in
// when none is known. Empty for a type with no value param, or a command whose
// params lack it: such a command reads "to" its intended value.
export function askedText(
  c: Cycled,
  ct: { value_param?: string; instance_param?: string } | undefined,
  noun?: string,
): string {
  const cycled = cycledAt(c);
  if (cycled) return cycled;
  if (!ct?.value_param) return "";
  const p = (c.params ?? {}) as Record<string, unknown>;
  const given = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));
  const value = p[ct.value_param];
  if (value === undefined || value === null) return "";
  const at = ct.instance_param ? p[ct.instance_param] : undefined;
  if (at === undefined || at === null) return given(value);
  return `${given(value)}, ${noun || ct.instance_param} ${given(at)}`;
}

// askedWait is what a command whose value param maps to a cycle waits to see,
// in its own terms (the architect's ruling of 2026-11-30 on #2915): the
// instance seen through the cycle's value, then at the value it intends after
// its delay ("outlet 1 off, then on after 10 s"), the delay the value's own,
// else the type's. It reads the type as it is now: the gate the server stamped
// on the command at issue is not on the command's read, so an edit to the type
// while a command is in flight rewords its wait. Empty for any other command
// (no value_map entry for the value given), whose tooltip keeps its own words.
export function askedWait(
  c: Cycled,
  ct: { value_param?: string; instance_param?: string; value_map?: unknown; settle_after_seconds?: number } | undefined,
  noun?: string,
): string {
  const cycled = cycledAt(c);
  if (cycled) return `${cycled} off, then on`;
  if (!ct?.value_param) return "";
  const p = (c.params ?? {}) as Record<string, unknown>;
  const given = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v));
  const value = p[ct.value_param];
  if (value === undefined || value === null) return "";
  const entry = ((ct.value_map ?? {}) as Record<string, { intended?: unknown; through?: unknown; settle_after_seconds?: number }>)[given(value)];
  if (!entry) return "";
  const at = ct.instance_param ? p[ct.instance_param] : undefined;
  const who = at === undefined || at === null ? "" : `${noun || ct.instance_param} ${given(at)} `;
  const delay = entry.settle_after_seconds ?? ct.settle_after_seconds;
  const after = delay ? ` after ${delay} s` : "";
  const intended = given(entry.intended);
  if (entry.through === undefined || entry.through === null) return `${who}${intended}${after}`;
  return `${who}${given(entry.through)}, then ${intended}${after}`;
}

export function observedText(c: Pick<Command, "observed">): string {
  const v = c.observed?.value as unknown;
  if (v === undefined || v === null) return "";
  return typeof v === "string" ? v : JSON.stringify(v);
}

// What the phase means for this command, in words: the teaching line its
// pill's tooltip carries.
// wait is what a value-param command waits to see (askedWait), which the
// awaiting-observation line says in place of the value it intends.
export function phaseHint(c: Command, wait?: string): string {
  const outpost = c.outpost ? `outpost ${c.outpost}` : "its outpost";
  const target = c.target ?? "its target";
  const want = intendedText(c);
  switch (c.phase) {
    case "queued":
      return `Waiting in the queue for ${outpost} to take it.`;
    case "delivered":
      if (c.settle_mode === "none") return `${outpost[0].toUpperCase()}${outpost.slice(1)} has it. Nothing is read back, so its report ends it: sent, not confirmed (settled if its driver says the reply decides), or failed.`;
      return `${outpost[0].toUpperCase()}${outpost.slice(1)} has it. Its reply decides nothing here: the next observation of ${target} taken after it runs does.`;
    case "awaiting-reply":
      return `${outpost[0].toUpperCase()}${outpost.slice(1)} sent it to the component; the component's reply settles it.`;
    case "awaiting-observation":
      if (wait) return `Waiting to see ${wait} before its settle window closes.`;
      return want
        ? `Waiting for an observation of ${target} that reads ${want} before its settle window closes.`
        : `Waiting for an observation of ${target} before its settle window closes.`;
    case "settled":
      return "It took effect: " + (c.reason ?? "its evidence agreed with what it set.");
    case "failed":
      return "It did not take effect: " + (c.reason ?? "its evidence contradicted what it set.");
    case "timed-out":
      if (c.settle_mode === "none") return "Its delivery window closed with no report from its outpost: " + (c.reason ?? "nothing reported.");
      return "Its settle window closed with no evidence either way: " + (c.reason ?? "nothing answered.");
    case "sent-not-confirmed":
      return "It may have taken effect. Check the component before sending it again: " + (c.reason ?? "nothing shows either way.");
  }
}

// One step of a command's arc, as the detail renders it: reached steps carry
// their time, a step the command skips (no endpoint carries it) is left out. A note says what the time
// alone hides: the delivered step is anchored on the first delivery, so the
// arc reads in time order, and a redelivered command notes how many times an
// outpost took it and when the last came.
export type CommandStep = { key: "issued" | "delivered" | "executed" | "terminal"; label: string; at?: string; reached: boolean; note?: string };

// deliveryNote is a redelivered command's history in words: how many times a
// outpost took it, and the last delivery as an offset from the issue. A command
// taken once, or not yet, has nothing the step's own time does not say.
export function deliveryNote(c: Pick<Command, "delivery_count" | "delivered_at" | "issued_at">): string | undefined {
  if (!c.delivery_count || c.delivery_count < 2) return undefined;
  const times = `delivered ${c.delivery_count} times`;
  return c.delivered_at ? `${times}, last ${offsetWords(c.issued_at, c.delivered_at)}` : times;
}

export function commandSteps(c: Command): CommandStep[] {
  const steps: CommandStep[] = [{ key: "issued", label: "Issued", at: c.issued_at, reached: true }];
  const carried = !!c.endpoint;
  if (carried) {
    steps.push({ key: "delivered", label: c.outpost ? `Delivered to ${c.outpost}` : "Delivered", at: c.first_delivered_at ?? c.delivered_at, reached: !!c.delivered_at, note: deliveryNote(c) });
    // A report can land after the command settled (a timeout, then the outpost's
    // late answer): the step is anchored on the settle so the arc reads in time
    // order, and notes when the report came.
    const late = !!c.executed_at && !!c.settled_at && !inFlight(c) && new Date(c.executed_at) > new Date(c.settled_at);
    steps.push({
      key: "executed",
      label: c.settle_mode === "none" ? "Carried out" : "Answered",
      at: late ? c.settled_at : c.executed_at,
      reached: !!c.executed_at,
      note: late ? `reported ${offsetWords(c.issued_at, c.executed_at!)}, after it settled` : undefined,
    });
  }
  const terminal = !inFlight(c);
  steps.push({
    key: "terminal",
    label: terminal ? `${PHASE_WORDS[c.phase][0].toUpperCase()}${PHASE_WORDS[c.phase].slice(1)}` : "Settles, fails or times out",
    at: c.settled_at,
    reached: terminal,
  });
  return steps;
}

// offsetWords is how long after `from` a transition came, as its step reads
// it: a tenth of a second under ten seconds (a reply lands in well under one),
// whole seconds under a minute, then minutes and seconds. Every step after the
// issue reads as an offset from it, so the arc says how long each leg took,
// which a clock time to the minute would hide.
export function offsetWords(from: string, to: string): string {
  const s = Math.max(0, (new Date(to).getTime() - new Date(from).getTime()) / 1000);
  if (s < 10) return `+${s.toFixed(1)}s`;
  if (s < 60) return `+${Math.round(s)}s`;
  const m = Math.floor(s / 60);
  return `+${m}m ${Math.round(s - m * 60)}s`;
}

// The window, in words, for an in-flight command: how long it has left to
// settle, or that it has closed and the next sweep will judge it. A
// fire-and-forget command's window is its delivery window.
export function windowWords(c: Pick<Command, "deadline" | "status" | "settle_mode">, now: number = Date.now()): string {
  if (!inFlight(c)) return "";
  const left = Math.round((new Date(c.deadline).getTime() - now) / 1000);
  const window = c.settle_mode === "none" ? "delivery window" : "window";
  return left > 0 ? `${window} closes in ${left}s` : `${window} closed, judging`;
}

// durationWords is a span of whole seconds as the card's Window reads it: bare
// seconds under a minute, then minutes with the seconds left over ("10m",
// "1m 30s").
export function durationWords(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  const rest = s - m * 60;
  return rest ? `${m}m ${rest}s` : `${m}m`;
}

// The opened card's "Settles from" and "Window" rows (#2975). A command that
// sets a value reads the binding's settle mode and the window its evidence has
// to arrive in. A fire-and-forget command (settle_mode "none") sets no value
// and has no settle window: its outpost's report of carrying it out settles it,
// within the delivery window that runs from its issue to its deadline.
export type SettleRows = { settlesFrom: { value: string; hint: string }; window: { label: string; value: string; hint: string } };

export function settleRows(c: Pick<Command, "settle_mode" | "settle_window_seconds" | "issued_at" | "deadline">): SettleRows {
  if (c.settle_mode === "none") {
    const delivery = (new Date(c.deadline).getTime() - new Date(c.issued_at).getTime()) / 1000;
    return {
      settlesFrom: {
        value: "its outpost's report",
        hint: "It sets no value, so no observation decides it: its outpost's report ends it: sent, not confirmed (settled if its driver says the reply decides), or failed.",
      },
      window: {
        label: "Delivery window",
        value: durationWords(delivery),
        hint: "How long its outpost has, from the issue, to take it and report it carried out before it times out.",
      },
    };
  }
  return {
    settlesFrom: { value: c.settle_mode, hint: "How its driver binding says it settles: the component's reply, or the next observation of what it sets." },
    window: { label: "Window", value: `${c.settle_window_seconds}s`, hint: "How long it waits for its evidence before it times out." },
  };
}

// The command types an operator can issue to a component: the ones a driver
// attached to one of its endpoints binds, since only those reach the
// component. Sorted, each once.
export function boundCommandTypes(componentId: string, endpoints: readonly Endpoint[], drivers: readonly Driver[]): string[] {
  const byName = new Map(drivers.map((d) => [d.name, d]));
  const out = new Set<string>();
  for (const e of endpoints) {
    if (e.component_id !== componentId || !e.driver) continue;
    for (const b of byName.get(e.driver)?.spec?.commands ?? []) out.add(b.command_type);
  }
  return [...out].sort();
}

// readCommandValue is the rule for the value an issue carries, by what the
// command type sets: a metric takes a number, a property any value (JSON when
// it parses as a JSON scalar, such as true or 42, else the text), and a
// fire-and-forget command none.
export type CommandValueDraft = { value?: unknown; error?: string };

export function readCommandValue(typed: string, targetKind: "property" | "metric" | undefined): CommandValueDraft {
  const t = typed.trim();
  if (!targetKind) return {};
  if (t === "") return { error: targetKind === "metric" ? "Enter the number to set." : "Enter the value to set." };
  if (targetKind === "metric") {
    const n = Number(t);
    return Number.isFinite(n) ? { value: n } : { error: "A metric takes a number." };
  }
  try {
    const v = JSON.parse(t) as unknown;
    if (typeof v === "number" && tooLarge(t)) return { error: TOO_LARGE };
    if (v === null || typeof v !== "object") return { value: v };
  } catch {
    // not JSON: the text is the value
  }
  return { value: t };
}
