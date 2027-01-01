import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import InfoTip from "./InfoTip";
import Button from "./Button";
import Picker from "./ui/Picker";
import { Bell, X } from "./icons";
import { bindSelectValue } from "../lib/selectvalue";
import { aboutPort, linePort, type CorrelationDraft, type Line } from "../lib/correlation_rules";
import { effectChoice, eventLabel, lineProblem, setLine, type Known } from "../lib/correlation_form";
import {
  addEvent,
  chosen,
  dropRelation,
  followWhere,
  linesOf,
  offered,
  pickRelation,
  removeEvent,
  triggerBox,
  triggerWhere,
  type Part,
} from "../lib/correlation_story";

// The three blocks a correlation rule is read and written in (#3759): if this
// happens, under these conditions, then any of these. Without change they are
// read-only.

// Each term as the glossary defines it, word for word; a test holds the two
// together.
export const TERMS = {
  relationship: "How two things in the fleet are joined, such as a PDU that powers a display, or a platform that manages a codec.",
  "root alarm": "An alarm that caused others; people are told about it alone.",
} as const;

export const FORM_HINTS = {
  relationship: TERMS.relationship,
  within: "Counted from the first event. It still counts if the first one is noticed up to 5 minutes late.",
  outage: "Fits only when the event's alarm is an outage, not when it only degrades its component.",
  port: "If nothing else took the device down, the switch port itself may be at fault. Then both alarms stay.",
} as const;

const UNITS = [
  { value: "m", label: "minutes" },
  { value: "h", label: "hours" },
  { value: "s", label: "seconds" },
];

type Change = (next: (d: CorrelationDraft) => CorrelationDraft) => void;

// The name an expression reads a block by. The trigger is related_event until
// the names change (#4604).
const NAMED: Record<Part, string> = { trigger: "related_event", follow: "event" };

export type EventBlockProps = {
  part: Part;
  draft: CorrelationDraft;
  known: Known;
  change?: Change;
  // How many alarms are open on each value, where every open alarm was read.
  openCounts?: ReadonlyMap<string, number>;
  // Show the name the expression reads this block by.
  named?: boolean;
  error?: string;
  read?: Parameters<typeof Picker>[0]["read"];
};

export function EventBlock(p: EventBlockProps): JSX.Element {
  const causes = () => p.draft.type === "caused_by";
  const title = () => (p.part === "trigger" ? "If this happens" : causes() ? "Then any of these roll up under it" : "Then any of these are related");
  const where = () => (p.part === "trigger" ? triggerWhere(p.draft) : followWhere(p.draft));
  const lines = () => linesOf(p.draft, p.part);
  const options = createMemo(() => {
    const held = new Set(lines().map((l) => l.value));
    return p.known.events
      .filter((e) => !held.has(e.value))
      .filter((e) => {
        // Nothing is offered that could never match.
        const next = addEvent(p.draft, p.part, e.value);
        const line = linesOf(next, p.part).find((l) => l.value === e.value)!;
        return !lineProblem(next, boxName(p.draft, p.part), line, p.known)?.never;
      })
      .map((e) => ({ e, open: p.openCounts?.get(e.value) ?? 0 }))
      .sort((a, b) => b.open - a.open || a.e.label.localeCompare(b.e.label))
      .map(({ e, open }) => ({
        value: e.value,
        label: e.label,
        detail: e.description || (e.rules.length > 1 ? e.rules.map((r) => r.label + (r.description ? `: ${r.description}` : "")).join(" ") : undefined),
        mark: () => <Mark alarm={e.alarm} open={open} />,
      }));
  });
  // A pick draws the picker afresh, so put the focus back on it.
  let adder: HTMLDivElement | undefined;
  const add = (value: string) => {
    p.change!((d) => addEvent(d, p.part, value));
    setTimeout(() => adder?.querySelector("input")?.focus());
  };
  return (
    <section class={["flex flex-col gap-2 rounded-box border p-3", p.part === "trigger" && causes() ? "border-primary/60" : "border-base-300"]} aria-label={title()}>
      <header class="flex items-start justify-between gap-2">
        <div class="flex min-w-0 flex-col">
          <h3 class="text-[15px] font-semibold">{title()}</h3>
          <span class="text-[13px] text-muted">
            <Show when={where()} fallback="Pick the relationship first">
              on <span class="text-base-content">{where()}</span>
            </Show>
          </span>
        </div>
        <Show when={p.part === "trigger" && causes() && !chosen(p.draft)[0]?.port}>
          <span class="flex flex-none items-center gap-1 text-[12px] font-semibold text-primary">
            root alarm
            <InfoTip label="root alarm" text={TERMS["root alarm"]} />
          </span>
        </Show>
      </header>
      <Show when={lines().length > 0}>
        <ul class="flex flex-col divide-y divide-base-300 border-t border-base-300">
          <For each={lines()} keyed={(l) => l.value}>
            {(l, i) => <LineView {...p} line={l()} any={i() > 0} />}
          </For>
        </ul>
      </Show>
      <Show when={p.change}>
        <div ref={adder} class="flex flex-col gap-1">
          {/* Drawn afresh after each pick, so the field is empty for the next. */}
          <For each={[lines().length]}>
            {() => (
              <Picker
                fit
                aria-label={p.part === "trigger" ? "Add an event that sets it off" : "Add an event that follows"}
                placeholder={lines().length ? "Or another event" : "Pick an event"}
                options={options()}
                value={null}
                onChange={(v) => v && add(v)}
                read={p.read}
              />
            )}
          </For>
          <Show when={p.error}>
            <span class="text-[11px] text-error">{p.error}</span>
          </Show>
        </div>
      </Show>
      <Show when={p.named}>
        <span class="text-[11px] text-faint">
          In the expression: <code class="font-data text-base-content">{NAMED[p.part]}</code>
        </span>
      </Show>
    </section>
  );
}

const boxName = (d: CorrelationDraft, part: Part): "upper" | "lower" => {
  const t = triggerBox(d);
  return part === "trigger" ? t : t === "upper" ? "lower" : "upper";
};

function Mark(p: { alarm: boolean; open: number }): JSX.Element {
  return (
    <span class="flex flex-none items-center gap-1.5 text-faint">
      <Show when={p.open}>
        <span class="text-[11px]">{p.open} open</span>
      </Show>
      <Show when={p.alarm}>
        <span role="img" aria-label="raises an alarm">
          <Bell size={12} />
        </span>
      </Show>
    </span>
  );
}

// One event, with what is set about it alone.
function LineView(p: EventBlockProps & { line: Line; any: boolean }): JSX.Element {
  const event = () => p.known.events.find((e) => e.value === p.line.value);
  const name = () => eventLabel(p.known.events, p.line.value);
  const box = () => boxName(p.draft, p.part);
  const root = () => p.part === "trigger" && p.draft.type === "caused_by";
  const port = () => !!chosen(p.draft)[0]?.port;
  const outage = () => root() && effectChoice(p.line, p.known);
  // A port is said only where the rule turns on it.
  const note = () => {
    if (port()) return root() ? "Only if something else took it down first, such as a PDU" : "";
    if (box() !== "upper" || p.draft.sameSystem || !aboutPort(p.line.value, p.draft.protocols)) return "";
    return linePort(p.draft, p.line) ? "Only the device on that port" : "Any device it joins, not only the one on that port";
  };
  const problem = () => (p.known.rules.length > 0 || p.known.events.length > 0 ? lineProblem(p.draft, box(), p.line, p.known) : undefined);
  return (
    <li class="flex items-start gap-2 py-2" data-testid="correlation-line">
      <div class="flex min-w-0 flex-1 flex-col gap-1">
        <Show when={p.any}>
          <span class="-mb-0.5 text-[11px] font-semibold uppercase tracking-wide text-faint">or</span>
        </Show>
        <span class="flex flex-wrap items-center gap-x-1.5 text-sm font-medium">
          <span class="break-words">{name()}</span>
          <Show when={event()?.alarm}>
            <Mark alarm open={0} />
          </Show>
          <Show when={(event()?.rules.length ?? 0) > 1}>
            <InfoTip
              label={`the event rules behind ${name()}`}
              text={`${event()!.rules.length} event rules read one value, ${p.line.value}, and a correlation rule takes any of them. ${event()!.rules.map((r) => r.label + (r.description ? `: ${r.description}` : ".")).join(" ")}`}
            />
          </Show>
        </span>
        <Show when={event()?.description}>{(text) => <span class="text-[12px] text-muted">{text()}</span>}</Show>
        <Show when={note()}>
          <span class="flex items-center gap-1 text-[12px] text-base-content/80">
            {note()}
            <Show when={port()}>
              <InfoTip label="the switch port" text={FORM_HINTS.port} />
            </Show>
          </span>
        </Show>
        <Show when={p.change} fallback={<Show when={p.line.effect}><span class="text-[12px] text-base-content/80">{p.line.effect === "outage" ? "Outage only" : "Degraded only"}</span></Show>}>
          {(change) => (
            <Show when={outage()}>
              <label class="flex min-h-7 items-center gap-2 text-[13px]">
                <input
                  type="checkbox"
                  class="checkbox checkbox-sm"
                  checked={p.line.effect !== ""}
                  onChange={(e) => change()((d) => setLine(d, box(), p.line.value, { effect: e.currentTarget.checked ? "outage" : "" }))}
                />
                <span>{p.line.effect === "degraded" ? "Degraded only" : "Outage only"}</span>
                <InfoTip label="outage only" text={FORM_HINTS.outage} />
              </label>
            </Show>
          )}
        </Show>
        <Show when={problem()}>
          {(why) => (
            <div role="status" class="alert alert-warning alert-soft flex flex-wrap items-center justify-between gap-2 px-2 py-1.5 text-[12px]" data-testid="correlation-problem">
              <span>{why().message}</span>
              <Show when={p.change && why().fix}>
                <Button intent="quiet" size="xs" onClick={() => p.change!(why().fix!.apply)}>{why().fix!.label}</Button>
              </Show>
            </div>
          )}
        </Show>
      </div>
      <Show when={p.change}>
        {(change) => (
          <Button intent="quiet" size="sm" square icon={X} label={`Remove ${name()}`} onClick={() => change()((d) => removeEvent(d, p.part, p.line.value))} />
        )}
      </Show>
    </li>
  );
}

// ---- the relationship and the time limit -----------------------------------

export function Conditions(p: {
  draft: CorrelationDraft;
  change?: Change;
  error?: (key: "protocols" | "timeLimit") => JSX.Element;
  // The expression, under the two.
  children?: JSX.Element;
}): JSX.Element {
  const held = () => chosen(p.draft);
  const number = () => p.draft.timeLimit.replace(/[^\d]/g, "");
  const unit = () => p.draft.timeLimit.replace(/\d/g, "") || "m";
  const within = (n: string, u: string) => p.change!((d) => ({ ...d, timeLimit: `${n}${u}` }));
  const options = () => offered(p.draft).map((r) => ({ value: r.key, label: r.label, detail: r.reaches }));
  const pick = (key: string) => p.change!((d) => pickRelation(d, key));
  return (
    <section class="flex flex-col gap-3 rounded-box border border-base-300 p-3" aria-label="Under these conditions">
      <h3 class="text-[15px] font-semibold">Under these conditions</h3>
      <div class="flex flex-col gap-1.5">
        <span class="flex items-center gap-1.5 text-[12px] font-medium text-base-content/70">
          Relationship
          <InfoTip label="relationship" text={FORM_HINTS.relationship} />
        </span>
        <For each={held()} keyed={(r) => r.key}>
          {(r) => (
            <div class="flex items-start gap-2 border-b border-base-300 pb-1.5" data-testid="correlation-relationship">
              <span class="flex min-w-0 flex-1 flex-col leading-snug">
                <span class="text-sm font-medium">{r().label}</span>
                <span class="text-[12px] text-muted">{r().reaches}</span>
              </span>
              <Show when={p.change}>
                <Button intent="quiet" size="sm" square icon={X} label={`Remove ${r().label}`} onClick={() => p.change!((d) => dropRelation(d, r().key))} />
              </Show>
            </div>
          )}
        </For>
        <Show when={p.change && offered(p.draft).length > 0}>
          <For each={[held().length]}>
            {() => (
              <Picker
                fit
                aria-label="Add a relationship"
                placeholder={held().length ? "Or another relationship" : "Pick a relationship"}
                options={options()}
                value={null}
                onChange={(v) => v && pick(v)}
              />
            )}
          </For>
        </Show>
        {p.error?.("protocols")}
      </div>
      <div class="flex flex-col gap-1">
        <span class="flex items-center gap-1.5 text-[12px] font-medium text-base-content/70">
          Within
          <InfoTip label="within" text={FORM_HINTS.within} />
        </span>
        <Show when={p.change} fallback={<span class="text-sm">{number()} {UNITS.find((u) => u.value === unit())?.label}</span>}>
          <div class="flex gap-2">
            <input class="input input-bordered w-20 font-data" inputmode="numeric" aria-label="Within" value={number()} onInput={(e) => within(e.currentTarget.value.replace(/[^\d]/g, ""), unit())} />
            <select ref={bindSelectValue(unit, () => UNITS)} class="select select-bordered w-32" aria-label="Unit of time" onChange={(e) => within(number(), e.currentTarget.value)}>
              <For each={UNITS}>{(u) => <option value={u.value}>{u.label}</option>}</For>
            </select>
          </div>
        </Show>
        {p.error?.("timeLimit")}
      </div>
      {p.children}
    </section>
  );
}
