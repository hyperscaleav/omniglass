import { For, Show, createEffect, createMemo, createSignal, createUniqueId, type JSX } from "solid-js";
import { useQuery } from "@tanstack/solid-query";
import Button from "./Button";
import Drawer from "./Drawer";
import Eyebrow from "./Eyebrow";
import InfoTip from "./InfoTip";
import KVStacked from "./KVStacked";
import IssueCommandForm from "./IssueCommandForm";
import { ChevronDown, ChevronRight, Plus, Zap } from "./icons";
import {
  PHASE_WORDS,
  askedText,
  askedWait,
  commandSteps,
  commandsPollMs,
  componentCommands,
  componentCommandsKey,
  inFlight,
  intendedText,
  observedText,
  offsetWords,
  phaseBadge,
  phaseHint,
  windowWords,
  type Command,
} from "../lib/commands";
import { createBoundCommands } from "../lib/bound_commands";
import { commandGap } from "../lib/command_form";
import { COMMAND_TYPES_KEY, listCommandTypes } from "../lib/command_types";
import { componentInstances, componentInstancesKey } from "../lib/component_instances";
import { rowNoun } from "../lib/instance_groups";
import { CLOCK_TICK_MS, createClock } from "../lib/clock";
import { describeError, fmtClock, fmtTime, rel } from "../lib/format";
import Tooltip from "./ui/Tooltip";

// CommandsPanel (#1155): a component's commands, newest first, each where it
// stands: in flight (queued for its outpost, delivered, awaiting the reply or the
// observation that settles it, with its window counting down) or terminal
// (settled, failed, timed out, with why). A row opens in place to the whole
// arc: each transition with its time, the evidence that decided it (the
// component's reply, masked of credentials, or the observed sample), and the
// endpoint, outpost and driver that carried it. It polls every second while
// anything is in flight and at the view's cadence at rest. With command:issue
// and a driver that binds a command, the panel offers Issue a command; the
// issue's toast opens the new command's row here (`open`). `component` is
// the address the reads take (the uuid the view is addressed by), `name` what
// the operator reads.
export default function CommandsPanel(props: {
  component: string;
  name: string;
  componentId?: string;
  open?: number;
  // The driver its product names, and the add-endpoint action (a caller who may
  // create one): the empty panel names the fix with them (#2466).
  productDriver?: string;
  onAddEndpoint?: () => void;
}): JSX.Element {
  const q = useQuery(() => ({
    queryKey: componentCommandsKey(props.component),
    queryFn: () => componentCommands(props.component),
    refetchInterval: (query) => commandsPollMs(query.state.data as Command[] | undefined),
  }));
  const reach = createBoundCommands(() => props.componentId);
  const canIssue = reach.canIssue;
  const bound = reach.bound;
  const gap = createMemo(() => (props.componentId ? commandGap(props.componentId, reach.endpoints(), reach.drivers(), props.productDriver) : undefined));
  const [issuing, setIssuing] = createSignal(false);

  const now = createClock(CLOCK_TICK_MS);
  const prefix = createUniqueId();
  const [opened, setOpened] = createSignal<ReadonlySet<number>>(new Set());
  const isOpen = (id: number) => opened().has(id);
  const toggle = (id: number) =>
    setOpened((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  // A row asked for by address (the issue's toast) opens, and scrolls into
  // view once it has rendered.
  createEffect(() => {
    const id = props.open;
    if (!id || !q.data?.some((c) => c.id === id)) return;
    setOpened((prev) => (prev.has(id) ? prev : new Set(prev).add(id)));
    queueMicrotask(() => document.getElementById(`command-row-${prefix}-${id}`)?.scrollIntoView?.({ block: "nearest" }));
  });
  // Rows keyed by id, never by the objects a poll hands back, so an open row
  // and its focus survive the next read.
  const ids = createMemo(() => (q.data ?? []).map((c) => c.id), undefined, {
    equals: (a, b) => a.length === b.length && a.every((x, i) => x === b[i]),
  });
  const byId = createMemo(() => new Map((q.data ?? []).map((c) => [c.id, c])));
  const flying = createMemo(() => (q.data ?? []).filter(inFlight).length);
  // What each command asked (askedText, #2915): its type, read from the catalog,
  // says whether it carries its value in a param, and the component's tables
  // name the row noun of the instance it names. The tables are read only when
  // some command's type has an instance param.
  const types = useQuery(() => ({ queryKey: COMMAND_TYPES_KEY, queryFn: listCommandTypes }));
  const typeOf = createMemo(() => new Map((types.data ?? []).map((t) => [t.name, t])));
  const instanced = createMemo(() => (q.data ?? []).some((c) => !!typeOf().get(c.command_type)?.instance_param));
  const tables = useQuery(() => ({
    queryKey: componentInstancesKey(props.componentId ?? props.component),
    queryFn: () => componentInstances(props.componentId ?? props.component),
    enabled: instanced(),
    retry: false,
  }));
  const nounOf = (c: Command) => {
    const k = (tables.data ?? []).find((x) => x.key === c.target);
    return k ? rowNoun(k) : "";
  };
  const asked = (c: Command) => askedText(c, typeOf().get(c.command_type), nounOf(c));
  const waits = (c: Command) => askedWait(c, typeOf().get(c.command_type), nounOf(c));

  return (
    <section data-testid="commands-panel" class="flex flex-col gap-1.5">
      <Eyebrow
        label="Commands"
        hint="What this component was told, and where each command stands: queued for its outpost, delivered, awaiting the reply or the observation that settles it, then settled, failed, or timed out when its settle window closed with no evidence."
        right={
          <span class="flex items-center gap-2">
            <Show when={flying()}>
              <span class="text-[11px] text-base-content/50" data-testid="commands-in-flight">{flying()} in flight</span>
            </Show>
            <Show when={canIssue() && bound().length > 0}>
              <Button size="xs" intent="action" icon={Zap} onClick={() => setIssuing(true)}>Issue a command</Button>
            </Show>
          </span>
        }
      />
      <Show when={q.error}>
        <div role="alert" class="alert alert-error alert-soft py-1.5 text-sm">
          <span>{describeError(q.error)}</span>
          <Button size="xs" intent="quiet" loading={q.isFetching} onClick={() => void q.refetch()}>Retry</Button>
        </div>
      </Show>
      <Show when={q.isPending}>
        <div class="rounded-box border border-base-300 px-3 py-3 text-[11.5px] text-base-content/45">Reading the commands…</div>
      </Show>
      <Show when={q.data}>
        <Show
          when={ids().length}
          fallback={
            <div class="rounded-box border border-base-300 px-3 py-3 text-sm text-base-content/55" data-testid="commands-empty">
              <Show
                when={canIssue() && reach.ready() && bound().length === 0}
                fallback={<>No commands issued to this component yet.</>}
              >
                <NoReach gap={gap()} onAdd={props.onAddEndpoint} />
              </Show>
            </div>
          }
        >
          <ol class="divide-y divide-base-300 rounded-box border border-base-300" aria-label={`Commands issued to ${props.name}`}>
            <For each={ids()}>
              {(id) => (
                <Show when={byId().get(id)}>
                  {(c) => (
                    <li id={`command-row-${prefix}-${id}`} data-testid={`command-${id}`} class="flex flex-col gap-1.5 px-3 py-2">
                      <CommandRow c={c()} asked={asked(c())} wait={waits(c())} now={now()} open={isOpen(id)} controls={`command-detail-${prefix}-${id}`} onToggle={() => toggle(id)} />
                      <Show when={isOpen(id)}>
                        <CommandDetail c={c()} asked={asked(c())} id={`command-detail-${prefix}-${id}`} />
                      </Show>
                    </li>
                  )}
                </Show>
              )}
            </For>
          </ol>
        </Show>
      </Show>
      <Drawer open={issuing()} onClose={() => setIssuing(false)} title={`Issue a command to ${props.name}`}>
        <IssueCommandForm component={props.component} name={props.name} componentId={props.componentId} types={bound()} close={() => setIssuing(false)} />
      </Drawer>
    </section>
  );
}

// NoReach is the empty panel's answer to "why can nothing be sent": the drivers
// its endpoints use that bind no command, which drivers do (its product's own
// first), and the way to add that endpoint.
const SHOWN_DRIVERS = 4;
function NoReach(props: { gap?: ReturnType<typeof commandGap>; onAdd?: () => void }): JSX.Element {
  const g = () => props.gap;
  const offers = () => (g()?.offering ?? []).slice(0, SHOWN_DRIVERS);
  const more = () => Math.max(0, (g()?.offering.length ?? 0) - SHOWN_DRIVERS);
  return (
    <div class="flex flex-col gap-1.5" data-testid="commands-no-reach">
      <p>
        No commands issued to this component yet, and none can reach it:{" "}
        <Show when={g()?.attachedWithout.length} fallback={<>no driver is attached to its endpoints.</>}>
          its only driver{g()!.attachedWithout.length > 1 ? "s" : ""} (<span class="font-data">{g()!.attachedWithout.join(", ")}</span>) bind{g()!.attachedWithout.length > 1 ? "" : "s"} no command.
        </Show>
      </p>
      <Show when={offers().length > 0}>
        <p>
          <Show when={g()?.productDriver} fallback={<>An endpoint with one of these drivers would let it take commands: </>}>
            {(pd) => (
              <>
                Its product names <span class="font-data">{pd().driver}</span>, which offers {pd().commands.join(", ")}; an endpoint attached with it would let it take commands. Others:{" "}
              </>
            )}
          </Show>
          <For each={offers().filter((o) => o.driver !== g()?.productDriver?.driver)}>
            {(o, i) => (
              <>
                <Show when={i() > 0}>; </Show>
                <span class="font-data">{o.driver}</span> ({o.commands.join(", ")})
              </>
            )}
          </For>
          <Show when={more() > 0}>{` and ${more()} more`}</Show>.
        </p>
      </Show>
      <Show when={props.onAdd}>
        <div>
          <Button size="xs" intent="action" icon={Plus} onClick={() => props.onAdd!()}>Add an endpoint</Button>
        </div>
      </Show>
    </div>
  );
}

// CommandRow is a command's one line: when, what to which value, its phase
// (an InfoTip saying what the phase means for it), and, in flight, its window;
// once terminal, why.
// A command whose type carries its value in a param reads as what was asked
// (asked: "reboot, outlet 1"); any other as "to" the value it intends.
function CommandRow(props: { c: Command; asked: string; wait: string; now: number; open: boolean; controls: string; onToggle: () => void }): JSX.Element {
  const want = () => intendedText(props.c);
  return (
    <div class="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-sm">
      <Tooltip as="span" tabIndex={0} class="w-14 shrink-0 text-[11px] tabular-nums text-base-content/45" content={fmtTime(props.c.issued_at)}>{rel(props.c.issued_at, props.now)}</Tooltip>
      <span class="font-data">{props.c.command_type}</span>
      <Show
        when={props.asked}
        fallback={
          <Show when={want()}>
            <span class="text-[11.5px] text-base-content/45">to</span>
            <span class="font-data">{want()}</span>
          </Show>
        }
      >
        <span class="font-data" data-testid="command-asked-line">{props.asked}</span>
      </Show>
      <InfoTip text={phaseHint(props.c, props.wait)} label={`${props.c.command_type}: ${PHASE_WORDS[props.c.phase]}`} class={`badge badge-sm ${phaseBadge(props.c.phase)}`}>
        <span data-testid="command-phase">{PHASE_WORDS[props.c.phase]}</span>
      </InfoTip>
      {/* Once terminal, why, on the line; an open row's detail says it whole
          instead of twice. */}
      <Show when={inFlight(props.c)} fallback={<span class="min-w-0 flex-1 truncate text-[11.5px] text-base-content/55">{props.open ? "" : props.c.reason}</span>}>
        <span class="min-w-0 flex-1 text-[11px] tabular-nums text-base-content/45">{windowWords(props.c, props.now)}</span>
      </Show>
      <Button
        square
        size="xs"
        icon={props.open ? ChevronDown : ChevronRight}
        label={`Details of ${props.c.command_type} command ${props.c.id}`}
        title="Open this command's arc: each transition with its time, the evidence that decided it, and what carried it"
        expanded={props.open}
        controls={props.controls}
        onClick={() => props.onToggle()}
      />
    </div>
  );
}

// clockTime is a moment to the second, the issue's time on the arc.
const clockTime = (iso: string) => fmtClock(iso, { seconds: true });

// CommandDetail is a command's whole arc, opened in place under its row: the
// issue's time, then each later transition as an offset from it.
function CommandDetail(props: { c: Command; asked: string; id: string }): JSX.Element {
  const steps = () => commandSteps(props.c);
  const observed = () => observedText(props.c);
  return (
    <div id={props.id} class="flex flex-col gap-2.5 rounded-box bg-base-200/40 px-3 py-2.5" data-testid="command-detail">
      <ol class="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[11.5px]" aria-label="The command's transitions">
        <For each={steps()}>
          {(s, i) => (
            <li class="flex items-center gap-1.5" data-step={s.key}>
              <Show when={i() > 0}>
                <span class="text-base-content/25" aria-hidden="true">›</span>
              </Show>
              <span classList={{ "text-base-content/85": s.reached, "text-base-content/35": !s.reached }}>{s.label}</span>
              <Show when={s.reached && s.at}>
                <Tooltip as="span" tabIndex={0} class="tabular-nums text-base-content/45" content={fmtTime(s.at!)}>
                  {i() === 0 ? clockTime(s.at!) : offsetWords(props.c.issued_at, s.at!)}
                </Tooltip>
              </Show>
              <Show when={s.note}>
                <Tooltip as="span" tabIndex={0} class="text-base-content/55" data-testid="command-delivery-note" content={props.c.delivered_at ? `Last delivered ${fmtTime(props.c.delivered_at)}` : undefined}>
                  {s.note}
                </Tooltip>
              </Show>
            </li>
          )}
        </For>
      </ol>
      <Show when={props.c.reason}>
        <p class="text-[12px] text-base-content/75" data-testid="command-reason">{props.c.reason}</p>
      </Show>
      <div class="grid grid-cols-2 gap-x-4 gap-y-2 md:grid-cols-4">
        <Show when={props.asked}>
          <KVStacked
            label="Asked"
            hint="What the operator asked, as the command's params name it; its settlement reads the value that asks for (a reboot settles on the outlet seen off, then on)."
            value={<span class="font-data" data-testid="command-asked">{props.asked}</span>}
          />
        </Show>
        <KVStacked label="Settles from" hint="How its driver binding says it settles: the component's reply, or the next observation of what it sets." value={props.c.settle_mode === "none" ? "nothing (it sets no value)" : props.c.settle_mode} />
        <KVStacked label="Window" hint="How long it waits for its evidence before it times out." value={`${props.c.settle_window_seconds}s`} mono />
        <Show when={props.c.endpoint}>
          <KVStacked label="Endpoint" hint="The endpoint it rides: the one an outpost took it over, else the one an outpost would." value={props.c.endpoint} mono />
        </Show>
        <Show when={props.c.outpost}>
          <KVStacked label="Outpost" value={props.c.outpost} mono />
        </Show>
        <Show when={props.c.driver}>
          <KVStacked label="Driver" hint="The driver whose command binding renders it and reads its reply." value={props.c.driver} mono />
        </Show>
        <Show when={props.c.target}>
          <KVStacked label="Sets" value={props.c.target} mono />
        </Show>
        <KVStacked label="Issued by" value={props.c.issuer || "a purged user"} />
      </div>
      <Show when={props.c.reply}>
        <div class="flex flex-col gap-1">
          <Eyebrow label="Reply" hint="The component's answer, as its outpost reported it, with the endpoint's login and anything labeled a credential masked." />
          <pre class="overflow-x-auto whitespace-pre-wrap break-all rounded-md bg-base-200/60 px-2 py-1.5 font-data text-[11px] text-base-content/75" data-testid="command-reply">{props.c.reply}</pre>
        </div>
      </Show>
      <Show when={observed()}>
        <KVStacked label="Observed" hint="The sample of what it sets that decided it." value={<span class="font-data text-sm">{observed()} <span class="text-[11px] text-base-content/45">at {fmtTime(props.c.observed!.at)}</span></span>} />
      </Show>
      <Show when={props.c.exec_error}>
        <KVStacked label="Execution error" value={<span class="font-data text-[12px] text-error">{props.c.exec_error}</span>} />
      </Show>
    </div>
  );
}
