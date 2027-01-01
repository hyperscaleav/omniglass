import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import InfoTip from "./InfoTip";
import Button from "./Button";
import Picker from "./ui/Picker";
import Truncate from "./ui/Truncate";
import SegmentedControl from "./ui/SegmentedControl";
import { Bell, Check, ChevronDown, X } from "./icons";
import { bindSelectValue } from "../lib/selectvalue";
import { PROTOCOLS, linePort, portRoot, protocolWord, type Box, type CorrelationDraft, type Line } from "../lib/correlation_rules";
import {
  addLine,
  boxWords,
  effectChoice,
  eventLabel,
  lineProblem,
  portWord,
  removeLine,
  setLine,
  setRoot,
  spoken,
  type Known,
} from "../lib/correlation_form";

// A correlation rule drawn as it is (#3759): the upstream box, the connection,
// the downstream box. The form writes on it, and a rule that can't be changed is
// the same picture with nothing to press.

// Each term as the glossary defines it, word for word; a test holds the two
// together.
export const TERMS = {
  upstream: "The thing a relationship starts from, which the other end depends on, such as the PDU that feeds a display.",
  downstream: "The thing a relationship points to, which depends on where it starts, such as the display a PDU feeds.",
  component: "One managed piece of equipment or service, an instance of a product, placed at a location and usually a member of a system.",
  connection: "A relationship type for one cable or link between two components, such as a power cord from a PDU's outlet or a network link from a switch's port, and what it carries.",
  "root alarm": "An alarm that caused others; people are told about it alone.",
  "caused alarm": "An alarm that a root alarm caused, as a correlation rule says. It is kept as its own alarm, grouped under the root, and its notifications are held back while it is one.",
} as const;

export const PICTURE_HINTS = {
  root: "Which box holds the cause. Downstream is for a port: it only notices that the component plugged into it has died.",
  within: "The longest time between the two events, from 1 minute to 168 hours.",
  connection: `${TERMS.connection} Any one of those picked will do.`,
  port: "Fits only when the event is about the very outlet or port the connection comes from.",
  outage: "Fits only when the event's alarm is an outage, not when it only degrades its component.",
  caused: "With the root alarm downstream, it must itself have a cause of its own.",
} as const;

const UNITS = [
  { value: "m", label: "minutes" },
  { value: "h", label: "hours" },
  { value: "s", label: "seconds" },
];

export default function CorrelationPicture(p: {
  draft: CorrelationDraft;
  known: Known;
  // Left out, the picture is read-only.
  change?: (next: (d: CorrelationDraft) => CorrelationDraft) => void;
  error?: (key: "upper" | "lower" | "protocols" | "timeLimit") => JSX.Element;
  read?: Parameters<typeof Picker>[0]["read"];
}): JSX.Element {
  return (
    <div class="flex flex-col" data-testid="correlation-picture">
      <BoxView box="upper" {...p} />
      <Wire {...p} />
      <BoxView box="lower" {...p} />
    </div>
  );
}

type Shared = Parameters<typeof CorrelationPicture>[0];

function BoxView(p: Shared & { box: Box }): JSX.Element {
  const words = () => boxWords(p.draft, p.box);
  const lines = () => p.draft[p.box];
  const term = () => (p.draft.sameSystem ? TERMS.component : TERMS[p.box === "upper" ? "upstream" : "downstream"]);
  const options = createMemo(() => {
    const held = new Set(lines().map((l) => l.value));
    return p.known.events
      .filter((e) => !held.has(e.value))
      .map((e) => ({
        value: e.value,
        label: e.label,
        detail: e.description || (e.rules.length > 1 ? e.rules.map((r) => r.label + (r.description ? `: ${r.description}` : "")).join(" ") : undefined),
        mark: e.alarm ? () => <AlarmMark /> : undefined,
      }));
  });
  // A pick draws the picker afresh, so put the focus back on it.
  let adder: HTMLDivElement | undefined;
  const add = (value: string) => {
    p.change!((d) => addLine(d, p.box, value));
    setTimeout(() => adder?.querySelector("input")?.focus());
  };
  return (
    <section class={["rounded-box border", words().role === "root alarm" ? "border-primary/60" : "border-base-300"]} aria-label={`${words().title} box`}>
      <header class="flex items-start justify-between gap-2 rounded-t-box bg-base-200 px-3 py-2">
        <div class="flex min-w-0 flex-col">
          <h3 class="flex items-center gap-1.5 text-[15px] font-semibold">
            {words().title}
            <InfoTip label={words().title} text={term()} />
          </h3>
          <Show when={words().under}>
            <span class="text-[12px] text-muted first-letter:uppercase">{words().under}</span>
          </Show>
        </div>
        <Show when={words().role}>
          {(role) => (
            <span class={["flex flex-none items-center gap-1 text-[12px]", role() === "root alarm" ? "font-semibold text-primary" : "text-muted"]}>
              {role()}
              <InfoTip label={role()} text={portRoot(p.draft) && role() === "root alarm" ? `${TERMS["root alarm"]} ${PICTURE_HINTS.caused}` : TERMS[role() as "root alarm" | "caused alarm"]} />
            </span>
          )}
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
          <div ref={adder} class="flex flex-col gap-1 border-t border-base-300 p-2">
            {/* Drawn afresh after each pick, so the field is empty for the next. */}
            <For each={[lines().length]}>
              {() => (
                <Picker
                  fit
                  aria-label={`Add an event to the ${words().title.toLowerCase()} box`}
                  placeholder={lines().length ? "Add another event" : "Add an event"}
                  options={options()}
                  value={null}
                  onChange={(v) => v && add(v)}
                  read={p.read}
                />
              )}
            </For>
            {p.error?.(p.box)}
          </div>
      </Show>
    </section>
  );
}

function AlarmMark(): JSX.Element {
  return (
    <span class="flex-none text-faint" role="img" aria-label="raises an alarm">
      <Bell size={12} />
    </span>
  );
}

// One event on one line, with what is set about it alone.
function LineView(p: Shared & { box: Box; line: Line; any: boolean }): JSX.Element {
  const event = () => p.known.events.find((e) => e.value === p.line.value);
  const name = () => eventLabel(p.known.events, p.line.value);
  const root = () => (p.draft.sameSystem ? "upper" : p.draft.root) === p.box;
  const port = () => (p.box === "upper" && !p.draft.sameSystem ? portWord(p.line, p.draft) : "");
  const outage = () => root() && p.draft.type === "caused_by" && effectChoice(p.line, p.known);
  const problem = () => (p.known.rules.length > 0 || p.known.events.length > 0 ? lineProblem(p.draft, p.box, p.line, p.known) : undefined);
  const chips = () =>
    [port() && linePort(p.draft, p.line) ? `Only on that ${port()}` : "", root() && p.line.effect ? (p.line.effect === "outage" ? "Outage only" : "Degraded only") : ""].filter(Boolean);
  return (
    <li class="flex items-start gap-2 px-3 py-2" data-testid="correlation-line">
      <div class="flex min-w-0 flex-1 flex-col gap-1">
        <Show when={p.any}>
          <span class="-mb-0.5 text-[11px] font-semibold uppercase tracking-wide text-faint">or</span>
        </Show>
        <span class="flex flex-wrap items-center gap-x-1.5 text-sm font-medium">
          <span class="break-words">{name()}</span>
          <Show when={event()?.alarm}>
            <AlarmMark />
          </Show>
          <Show when={(event()?.rules.length ?? 0) > 1}>
            <InfoTip
              label={`the event rules behind ${name()}`}
              text={`${event()!.rules.length} event rules read one value, ${p.line.value}, and a correlation rule takes any of them. ${event()!.rules.map((r) => r.label + (r.description ? `: ${r.description}` : ".")).join(" ")}`}
            />
          </Show>
        </span>
        <Show when={event()?.description}>{(text) => <Truncate class="text-[12px] text-muted" text={text()} />}</Show>
        <Show when={p.change} fallback={<Show when={chips().length}><span class="text-[12px] text-base-content/80">{chips().join(", ")}</span></Show>}>
          {(change) => (
            <>
              <Show when={port()}>
                <label class="flex min-h-7 items-center gap-2 text-[13px]">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-sm"
                    checked={linePort(p.draft, p.line)}
                    disabled={portRoot(p.draft)}
                    onChange={(e) => change()((d) => setLine(d, p.box, p.line.value, { samePort: e.currentTarget.checked }))}
                  />
                  <span>Only on that {port()}</span>
                  <InfoTip label={`only on that ${port()}`} text={PICTURE_HINTS.port} />
                </label>
              </Show>
              <Show when={outage()}>
                <label class="flex min-h-7 items-center gap-2 text-[13px]">
                  <input
                    type="checkbox"
                    class="checkbox checkbox-sm"
                    checked={p.line.effect !== ""}
                    onChange={(e) => change()((d) => setLine(d, p.box, p.line.value, { effect: e.currentTarget.checked ? "outage" : "" }))}
                  />
                  <span>{p.line.effect === "degraded" ? "Degraded only" : "Outage only"}</span>
                  <InfoTip label="outage only" text={PICTURE_HINTS.outage} />
                </label>
              </Show>
            </>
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
          <Button intent="quiet" size="sm" square icon={X} label={`Remove ${name()}`} onClick={() => change()((d) => removeLine(d, p.box, p.line.value))} />
        )}
      </Show>
    </li>
  );
}

const CHIP = "relative flex min-h-8 cursor-pointer items-center gap-1.5 rounded-full border border-base-content/25 px-3 text-[13px] text-muted has-checked:border-primary has-checked:bg-primary/15 has-checked:font-medium has-checked:text-base-content has-focus-visible:ring-1 has-focus-visible:ring-primary";

// The line between the boxes: which way the cause runs, what joins the two and
// how close in time they must be.
function Wire(p: Shared): JSX.Element {
  const held = () => {
    const known = PROTOCOLS.map((x) => x.name);
    return [...known, ...p.draft.protocols.filter((x) => !known.includes(x))];
  };
  const causes = () => p.draft.type === "caused_by" && !p.draft.sameSystem;
  const number = () => p.draft.timeLimit.replace(/[^\d]/g, "");
  const unit = () => p.draft.timeLimit.replace(/\d/g, "") || "m";
  const within = (n: string, u: string) => p.change!((d) => ({ ...d, timeLimit: `${n}${u}` }));
  const pick = (name: string, on: boolean) => p.change!((d) => ({ ...d, sameSystem: false, protocols: on ? [...d.protocols, name] : d.protocols.filter((x) => x !== name) }));
  return (
    <div class="ml-5 flex flex-col gap-3 border-l-2 border-primary/50 py-3 pl-4">
      <Show when={causes()}>
        <span class="flex items-center gap-1 text-sm font-semibold text-primary" data-testid="correlation-direction">
          <Show when={p.draft.root === "upper"} fallback={<span class="rotate-180"><ChevronDown size={16} /></span>}>
            <ChevronDown size={16} />
          </Show>
          causes
        </span>
      </Show>
      <Show
        when={p.change}
        fallback={
          <span class="text-[13px]">
            <span class="font-medium">{p.draft.sameSystem ? "No connection needed" : p.draft.protocols.map(protocolWord).join(" or ")}</span>
            <span class="text-muted">, within {spoken(p.draft.timeLimit)}</span>
          </span>
        }
      >
        <fieldset class="flex flex-col gap-1.5">
          <legend class="mb-1.5 flex items-center gap-1.5 text-[12px] font-medium text-base-content/70">
            Connection
            <InfoTip label="connection" text={PICTURE_HINTS.connection} />
          </legend>
          <div class="flex flex-wrap gap-1.5">
            <For each={held()}>
              {(name) => (
                <label class={CHIP}>
                  <input type="checkbox" class="absolute inset-0 cursor-pointer opacity-0" aria-label={protocolWord(name)} checked={!p.draft.sameSystem && p.draft.protocols.includes(name)} onChange={(e) => pick(name, e.currentTarget.checked)} />
                  <Show when={!p.draft.sameSystem && p.draft.protocols.includes(name)}>
                    <Check size={13} />
                  </Show>
                  {protocolWord(name)}
                </label>
              )}
            </For>
            {/* Only a Related to rule joins two events nothing connects. */}
            <Show when={p.draft.type === "related_to"}>
              <label class={CHIP}>
                <input type="checkbox" class="absolute inset-0 cursor-pointer opacity-0" aria-label="Same system" checked={p.draft.sameSystem} onChange={(e) => p.change!((d) => ({ ...d, sameSystem: e.currentTarget.checked, protocols: [] }))} />
                <Show when={p.draft.sameSystem}>
                  <Check size={13} />
                </Show>
                Same system
              </label>
            </Show>
          </div>
          {p.error?.("protocols")}
        </fieldset>
        <div class="flex flex-col gap-1">
          <span class="flex items-center gap-1.5 text-[12px] font-medium text-base-content/70">
            Within
            <InfoTip label="within" text={PICTURE_HINTS.within} />
          </span>
          <div class="flex gap-2">
            <input class="input input-bordered w-20 font-data" inputmode="numeric" aria-label="Within" value={number()} onInput={(e) => within(e.currentTarget.value.replace(/[^\d]/g, ""), unit())} />
            <select ref={bindSelectValue(unit, () => UNITS)} class="select select-bordered w-32" aria-label="Unit of time" onChange={(e) => within(number(), e.currentTarget.value)}>
              <For each={UNITS}>{(u) => <option value={u.value}>{u.label}</option>}</For>
            </select>
          </div>
          {p.error?.("timeLimit")}
        </div>
        <Show when={causes()}>
          <div class="flex flex-wrap items-center gap-2">
            <span class="flex items-center gap-1.5 text-[12px] font-medium text-base-content/70">
              Root alarm
              <InfoTip label="root alarm side" text={PICTURE_HINTS.root} />
            </span>
            <SegmentedControl
              label="Root alarm"
              options={[{ value: "upper", label: "Upstream" }, { value: "lower", label: "Downstream" }]}
              value={p.draft.root}
              onChange={(v) => p.change!((d) => setRoot(d, v as Box))}
            />
          </div>
        </Show>
      </Show>
    </div>
  );
}
