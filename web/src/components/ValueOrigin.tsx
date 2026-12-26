import { entityLabel } from "../lib/entities";
import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

import type { ValueOriginBody } from "../api/api.gen";
import { calcRuleHref } from "../lib/calc_rules";
import { ruleHref } from "./RuleLink";
import { Info } from "./icons";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { relationshipsHref } from "../lib/relationships";

// ValueOrigin (#2864): the one mark that says where a value the console shows
// came from, on every property row, vital, metric card, instance row and event
// row. The server works the answer out from the sample and the driver catalog
// (internal/valueorigin); this renders it and derives nothing: the compact
// label is the line, the summary is the one sentence of what collection did,
// shown in the house Tooltip on hover or focus. A calc rule's or event rule's
// output links its rule by id (so a rename leaves the link working); a managing component
// the caller cannot read is named and nothing more.
//
// Quiet by default on the surfaces that carry a value among others (a vital, a
// metric card, a property row, an event row): `quiet` draws a small source mark
// instead of the line, so a row stays as scannable as it was and a card's title
// never gives width to origin text. The mark is a button, so it is a tab stop;
// the sentence is its accessible name and its tooltip. The Telemetry list's
// Source, the reconciliation and the detail lines state it in full.
//
// The sentence is also the trigger's accessible name, not only the hover: a
// tooltip has no keyboard or touch equivalent for a reader who cannot hover,
// so the fact must be in the name, and the trigger is a tab stop that reveals
// the same words on focus.
export type ValueOriginData = ValueOriginBody;

const lineClass = "inline-block max-w-full cursor-help truncate align-baseline text-[11px] text-faint hover:text-muted focus:outline-none focus-visible:ring-1 focus-visible:ring-primary/60";

// nameLinked draws a sentence the server wrote with the managing component's
// name in it as a link to that component, when the caller may view it (the
// origin carries its id then). The server owns the words; this only turns the name into a place to
// go, by mouse and by keyboard. With no id, or a name the sentence does not
// hold, the text is drawn as it came.
export function nameLinked(text: string, o: ValueOriginData): JSX.Element {
  const ref = o.managed_by ?? o.scheduled_by;
  const shown = ref ? entityLabel({ label: ref.label, name: ref.name }) : "";
  const at = ref?.id ? text.indexOf(shown) : -1;
  if (!ref?.id || at < 0) return text;
  return (
    <>
      {text.slice(0, at)}
      <a href={withBase(relationshipsHref("component", ref.id))} data-testid="value-origin-upstream" class="underline decoration-base-content/40 underline-offset-2 hover:decoration-current focus-visible:ring-1 focus-visible:ring-primary/60">{shown}</a>
      {text.slice(at + shown.length)}
    </>
  );
}

// ruleLine is a rule's output: "by calc rule room-occupancy", linked.
function ruleLine(o: ValueOriginData): JSX.Element {
  const calc = o.kind === "calculated";
  const href = () => (calc ? calcRuleHref(o.rule_id!) : ruleHref(o.rule_id!));
  return (
    <>
      {calc ? "by calc rule" : "by event rule"}{" "}
      <Show when={o.rule_id} fallback={<span class="font-data">{o.rule}</span>}>
        <a href={withBase(href())} class="font-data text-base-content/70 hover:underline">{o.rule}</a>
      </Show>
    </>
  );
}

const markClass = "inline-flex flex-none cursor-help items-center align-middle text-faint transition-colors hover:text-base-content/70 focus:outline-none focus-visible:text-primary focus-visible:ring-1 focus-visible:ring-primary/60";

export default function ValueOrigin(props: { origin?: ValueOriginData | null; class?: string; quiet?: boolean; noRule?: boolean }): JSX.Element {
  return (
    <Show when={props.origin}>
      {(o) => (
        <Show
          when={!props.quiet}
          fallback={
            <>
              {/* A rule's output keeps its link even when quiet: the rule is a
                  place to go, not provenance noise. noRule is for a caller that
                  already shows the rule's link beside the value. */}
              <Show when={!props.noRule && (o().kind === "calculated" || o().kind === "derived") && o().rule}>
                <span class="text-[11px] text-faint">{ruleLine(o())}</span>{" "}
              </Show>
              <Tooltip
                data-testid="value-origin"
                data-origin-kind={o().kind}
                aria-label={o().summary}
                class={`${markClass} ${props.class ?? ""}`}
                content={o().summary}
              >
                <Info size={12} />
              </Tooltip>
            </>
          }
        >
        <Tooltip
          as="span"
          tabIndex={0}
          data-testid="value-origin"
          data-origin-kind={o().kind}
          aria-label={o().summary}
          class={`${lineClass} ${props.class ?? ""}`}
          content={o().summary}
        >
          <Show when={(o().kind === "calculated" || o().kind === "derived") && o().rule} fallback={nameLinked(o().label, o())}>
            {ruleLine(o())}
          </Show>
        </Tooltip>
        </Show>
      )}
    </Show>
  );
}

// ValueOriginLine is the detail panel's form: the whole sentence under an
// "Origin" label, for a value's drawer or an event's open row.
export function ValueOriginLine(props: { origin?: ValueOriginData | null }): JSX.Element {
  return (
    <Show when={props.origin}>
      {(o) => (
        <p data-testid="value-origin-line" data-origin-kind={o().kind} class="flex flex-wrap items-baseline gap-x-2 text-[12px]">
          <span class="text-[10.5px] font-semibold uppercase tracking-wide text-faint">Origin</span>
          <span class="text-base-content/85">{nameLinked(o().summary, o())}</span>
        </p>
      )}
    </Show>
  );
}
