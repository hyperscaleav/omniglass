import { For, Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import KVStacked from "./KVStacked";
import { ChevronDown, ChevronRight } from "./icons";
import {
  PHASE_WORDS,
  askedText,
  askedWait,
  commandSteps,
  inFlight,
  intendedText,
  observedText,
  offsetWords,
  phaseBadge,
  phaseHint,
  settleRows,
  windowWords,
  type Command,
} from "../lib/commands";
import { commandTypesQuery } from "../lib/command_types";
import { componentInstancesQuery } from "../lib/component_instances";
import { rowNoun } from "../lib/instance_groups";
import { fmtClock, fmtTime, rel } from "../lib/format";
import Tooltip from "./ui/Tooltip";
import { withBase } from "../lib/base";
import { endHref } from "../lib/relationships";
import { entityLabel } from "../lib/entities";

// CommandItem (#2929): a command as an item of an event list. Collapsed it is
// one quiet line, never wrapped: when, what was asked, and its outcome with the
// one-line reason (or, in flight, how long its window has left). Opened in
// place it shows the lifecycle, then the detail in three groups: what was
// asked, how it settled, where it ran. The row carries its own toggle, so the
// row itself is not a button (the design system's rule for a row with
// controls). The Timeline opens a command's mark onto a list of these.
//
// A command whose type carries its value in a param reads as what was asked
// (asked: "reboot, outlet 1", by the row noun of the table it names); any other
// as "to" the value it intends (#2915). The catalog and the component's tables
// are the console's cached reads, so a list of items shares them.
export default function CommandItem(props: { c: Command; now: number; open: boolean; onToggle: () => void; id?: string; href?: string }): JSX.Element {
  const types = useRead(commandTypesQuery);
  const type = createMemo(() => (types.data ?? []).find((t) => t.name === props.c.command_type));
  const owner = () => props.c.component_id;
  const tables = useRead(componentInstancesQuery, () => !!type()?.instance_param && !!owner() && ([owner()] as const), { retry: false });
  const noun = () => {
    const k = (tables.data ?? []).find((x) => x.key === props.c.target);
    return k ? rowNoun(k) : "";
  };
  const asked = () => askedText(props.c, type(), noun());
  const wait = () => askedWait(props.c, type(), noun());
  const detailId = () => `command-detail-${props.id ?? props.c.id}`;

  return (
    <li id={props.id} data-testid={`command-${props.c.id}`} class="flex flex-col gap-1.5 px-2 py-1">
      <Line c={props.c} asked={asked()} wait={wait()} now={props.now} open={props.open} controls={detailId()} onToggle={props.onToggle} />
      <Show when={props.open}>
        <Detail c={props.c} asked={asked()} id={detailId()} href={props.href} />
      </Show>
    </li>
  );
}

function Line(props: { c: Command; asked: string; wait: string; now: number; open: boolean; controls: string; onToggle: () => void }): JSX.Element {
  const want = () => intendedText(props.c);
  return (
    <div data-testid="command-line" class="flex min-h-6 flex-nowrap items-center gap-x-2 text-sm">
      <Button reads
        square
        size="xs"
        icon={props.open ? ChevronDown : ChevronRight}
        label={`Details of ${props.c.command_type} command ${props.c.id}`}
        title="Open this command: its lifecycle, then what was asked, how it settled and where it ran"
        expanded={props.open}
        controls={props.controls}
        onClick={() => props.onToggle()}
      />
      <Tooltip as="span" tabIndex={0} class="w-14 shrink-0 text-[11px] tabular-nums text-faint" content={fmtTime(props.c.issued_at)}>{rel(props.c.issued_at, props.now)}</Tooltip>
      <span class="flex min-w-0 shrink items-baseline gap-x-1.5 truncate">
        <span class="font-data">{props.c.command_type}</span>
        <Show
          when={props.asked}
          fallback={
            <Show when={want()}>
              <span class="text-[11.5px] text-faint">to</span>
              <span class="font-data">{want()}</span>
            </Show>
          }
        >
          <span class="font-data" data-testid="command-asked-line">{props.asked}</span>
        </Show>
      </span>
      <InfoTip text={phaseHint(props.c, props.wait)} label={`${props.c.command_type}: ${PHASE_WORDS[props.c.phase]}`} class={`badge badge-sm shrink-0 ${phaseBadge(props.c.phase)}`}>
        <span data-testid="command-phase">{PHASE_WORDS[props.c.phase]}</span>
      </InfoTip>
      {/* Once terminal, why, on the line; an open item's detail says it whole
          instead of twice. */}
      <Show when={inFlight(props.c)} fallback={<span class="min-w-0 flex-1 truncate text-[11.5px] text-muted">{props.open ? "" : props.c.reason}</span>}>
        <span class="min-w-0 flex-1 truncate text-[11px] tabular-nums text-faint">{windowWords(props.c, props.now)}</span>
      </Show>
    </div>
  );
}

// clockTime is a moment to the second, the issue's time on the lifecycle.
const clockTime = (iso: string) => fmtClock(iso, { seconds: true });

function Group(props: { label: string; children: JSX.Element }): JSX.Element {
  return (
    <div role="group" aria-label={props.label} class="flex flex-col gap-1.5">
      <span class="eyebrow" aria-hidden="true">{props.label}</span>
      {props.children}
    </div>
  );
}

// SentVia names the component that passed a command on (#3633), as a link to its
// page. One the reader may not open is its name as plain text (#3869), and a
// deleted one has no name left.
function SentVia(props: { via: NonNullable<Command["via"]> }): JSX.Element {
  const name = () => entityLabel({ name: props.via.component ?? "", label: props.via.component_label });
  return (
    <Show when={name()} fallback="a deleted component">
      <Show when={props.via.component_id} fallback={name()}>
        {(id) => <a href={withBase(endHref("component", id()))} class="link link-primary">{name()}</a>}
      </Show>
    </Show>
  );
}

// Detail is a command's whole arc, opened in place under its line: the issue's
// time, then each later transition as an offset from it, then the three groups.
function Detail(props: { c: Command; asked: string; id: string; href?: string }): JSX.Element {
  const steps = () => commandSteps(props.c);
  const observed = () => observedText(props.c);
  const settle = () => settleRows(props.c);
  const ranOn = () => !!(props.c.via || props.c.endpoint || props.c.outpost || props.c.driver);
  return (
    <div id={props.id} class="ml-7 flex flex-col gap-2.5 rounded-box bg-base-200/40 px-3 py-2.5" data-testid="command-detail">
      <ol class="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11.5px]" aria-label="The command's transitions">
        <For each={steps()}>
          {(s, i) => (
            <li class="flex items-center gap-1.5" data-step={s.key}>
              <Show when={i() > 0}>
                <span class="text-faint" aria-hidden="true">›</span>
              </Show>
              <span class={{ "text-base-content/85": s.reached, "text-faint": !s.reached }}>{s.label}</span>
              <Show when={s.reached && s.at}>
                <Tooltip as="span" tabIndex={0} class="tabular-nums text-faint" content={fmtTime(s.at!)}>
                  {i() === 0 ? clockTime(s.at!) : offsetWords(props.c.issued_at, s.at!)}
                </Tooltip>
              </Show>
              <Show when={s.note}>
                <Tooltip as="span" tabIndex={0} class="text-muted" data-testid="command-delivery-note" content={props.c.delivered_at ? `Last delivered ${fmtTime(props.c.delivered_at)}` : undefined}>
                  {s.note}
                </Tooltip>
              </Show>
            </li>
          )}
        </For>
      </ol>
      <div class="grid gap-x-6 gap-y-3 md:grid-cols-3">
        <Group label="Request">
          <Show when={props.asked}>
            <KVStacked
              label="Asked"
              hint="What the operator asked, as the command's params name it; its settlement reads the value that asks for (a reboot settles on the outlet seen off, then on)."
              value={<span class="font-data" data-testid="command-asked">{props.asked}</span>}
            />
          </Show>
          <Show when={props.c.target}>
            <KVStacked label="Sets" value={props.c.target} mono />
          </Show>
          <KVStacked label="Issued by" value={props.c.issuer || "a purged user"} />
          <Show when={props.href}>
            {(href) => <a href={withBase(href())} class="link link-primary text-[12px]" aria-label="Link to this command">Link to this command</a>}
          </Show>
        </Group>
        <Group label="Result">
          <Show when={props.c.reason}>
            <p class="text-[12px] text-base-content/75" data-testid="command-reason">{props.c.reason}</p>
          </Show>
          <KVStacked label="Settles from" hint={settle().settlesFrom.hint} value={settle().settlesFrom.value} />
          <KVStacked label={settle().window.label} hint={settle().window.hint} value={settle().window.value} mono />
          <Show when={observed()}>
            <KVStacked label="Observed" hint="The sample of what it sets that decided it." value={<span class="font-data text-sm">{observed()} <span class="text-[11px] text-faint">at {fmtTime(props.c.observed!.at)}</span></span>} />
          </Show>
          <Show when={props.c.exec_error}>
            <KVStacked label="Execution error" value={<span class="font-data text-[12px] text-error">{props.c.exec_error}</span>} />
          </Show>
          <Show when={props.c.reply}>
            <div class="flex flex-col gap-1">
              <Eyebrow label="Reply" hint="The component's answer, as its outpost reported it, with the endpoint's login and anything labeled a credential masked." />
              <pre class="overflow-x-auto whitespace-pre-wrap break-all rounded-md bg-base-200/60 px-2 py-1.5 font-data text-[11px] text-base-content/75" data-testid="command-reply">{props.c.reply}</pre>
            </div>
          </Show>
        </Group>
        <Show when={ranOn()}>
          <Group label="Path">
            <Show when={props.c.via}>
              {(via) => (
                <KVStacked
                  label="Sent via"
                  hint={
                    via().relationship_type === "connection"
                      ? "The PDU or switch that feeds this component, which switched it. The endpoint, outpost and driver below are that component's."
                      : "The component that manages this one and passed the command on to it. The endpoint, outpost and driver below are that component's."
                  }
                  value={<SentVia via={via()} />}
                />
              )}
            </Show>
            <Show when={props.c.endpoint}>
              <KVStacked label="Endpoint" hint="The endpoint it rides: the one an outpost took it over, else the one an outpost would." value={props.c.endpoint} mono />
            </Show>
            <Show when={props.c.outpost}>
              <KVStacked label="Outpost" value={props.c.outpost} mono />
            </Show>
            <Show when={props.c.driver}>
              <KVStacked label="Driver" hint="The driver whose command binding renders it and reads its reply." value={props.c.driver} mono />
            </Show>
          </Group>
        </Show>
      </div>
    </div>
  );
}
