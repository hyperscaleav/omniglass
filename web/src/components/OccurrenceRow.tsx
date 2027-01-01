import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { fmtTime } from "../lib/format";
import Time from "./Time";
import { formatAttributes } from "../lib/events";
import { arrivedApart, messageParts, type Occurrence } from "../lib/occurrence";
import AlarmTimeline, { createTimelineToggles } from "./AlarmTimeline";
import RuleLink from "./RuleLink";
import RelatedList from "./RelatedList";
import UpstreamLink from "./UpstreamLink";
import ValueOrigin, { ValueOriginLine } from "./ValueOrigin";
import Tooltip from "./ui/Tooltip";

// OccurrenceRow is the one row an event or a log line wears wherever it is listed
// (#2437), laid out as a grid: the relative time (the absolute on hover), a kind
// badge (an event's key, or a log's severity colored by level, info muted), the
// source where the list spans several entities, and the message (a log's facility
// inline before it) clamped to one line with the full text on hover, so a long unbroken
// message never widens the row. Clicking the row opens its detail in place: the
// message wrapped in full, its source, correlation id, structured attributes, the
// rule that derived it and the alarm it moved. An internal id in a message (a task's
// 64-hex id) reads as a short labelled reference, never raw.

// Message renders the message with each internal id as a short labelled
// reference; the full id rides the reference's title.
function Message(p: { text: string }): JSX.Element {
  const parts = createMemo(() => messageParts(p.text));
  return (
    <For each={parts()}>
      {(part) =>
        "ref" in part ? (
          <Tooltip as="span" class="badge badge-ghost badge-xs align-baseline font-data" content={part.ref} data-testid="message-ref">
            {part.label} {part.short}
          </Tooltip>
        ) : (
          part.text
        )
      }
    </For>
  );
}

// wraps puts the message on a line of its own where the row's container is
// narrow (#1832): the fixed columns would leave it no width.
export default function OccurrenceRow(p: { o: Occurrence; showSource?: boolean; wraps?: boolean }): JSX.Element {
  const [open, setOpen] = createSignal(false);
  // Each row owns its timeline toggle: a rule's fire and clear events carry the
  // same alarm, and opening one opens only that row.
  const timelines = createTimelineToggles();
  const attrs = createMemo(() => formatAttributes(p.o.attributes));
  const labels = createMemo(() => formatAttributes(p.o.labels));
  // Every row is the same fixed-width grid so its fields line up down the list, and
  // across an events list and a logs list stacked on one page: time, the kind badge
  // (an event's key or a log's severity), source (only where entries come from
  // several), then the message taking the rest. A log's facility rides inline before
  // its message, so no row carries an empty slot.
  const columns = () => ["4.5rem", "8rem", p.showSource ? "9rem" : "", "minmax(0,1fr)"].filter(Boolean).join(" ");
  const muted = () => p.o.kind === "log" && ["info", "informational", "debug", "trace"].includes(p.o.badge.toLowerCase());
  const detailId = `occ-${Math.random().toString(36).slice(2, 9)}`;
  const facts = createMemo(() => {
    const o = p.o;
    const out: [string, string][] = [];
    // The source is the channel; the endpoint that collected the line usually
    // shares its name, so the source is shown only where it says something more.
    if (o.source && (o.source !== o.instance || p.showSource || o.owner)) out.push(["Source", o.source]);
    if (o.instance) out.push(["Via", o.instance]);
    if (o.provenance) out.push(["Provenance", o.provenance]);
    if (o.origin) out.push(["Arrived", o.origin]);
    if (o.facility) out.push(["Facility", o.facility]);
    if (o.correlationId) out.push(["Correlation", o.correlationId]);
    if (arrivedApart(o)) out.push(["Received", fmtTime(o.receivedAt!)]);
    return out;
  });
  return (
    <li data-testid="occurrence-row" data-kind={p.o.kind} class="flex min-w-0 flex-col gap-1.5 px-3 py-1.5">
      <div class={["flex min-w-0 items-center gap-2", { "@max-2xl:flex-wrap": p.wraps }]}>
        <button
          type="button"
          class={["grid min-w-0 flex-1 cursor-pointer items-center gap-x-3 text-left", { "@max-2xl:flex @max-2xl:basis-full @max-2xl:flex-wrap": p.wraps }]}
          style={{ "grid-template-columns": columns() }}
          aria-expanded={open() ? "true" : "false"}
          aria-controls={detailId}
          onClick={() => setOpen((v) => !v)}
        >
          <span data-testid="occurrence-time" class="text-[11px] text-faint"><Time iso={p.o.ts} /></span>
          <Tooltip as="span" data-testid="occurrence-badge" content={p.o.badge} class={`badge badge-sm min-w-0 max-w-full justify-self-start font-data text-[10px] ${muted() ? "badge-ghost text-faint" : p.o.badgeClass}`}><span class="truncate">{p.o.badge}</span></Tooltip>
          <Show when={p.showSource}>
            <Tooltip as="span" data-testid="occurrence-source" class="min-w-0 truncate font-data text-[11px] text-muted" content={p.o.owner ?? p.o.source}>{p.o.owner ?? p.o.source}</Tooltip>
          </Show>
          <Tooltip as="span" class={`min-w-0 truncate text-sm text-base-content/80 ${p.wraps ? "@max-2xl:basis-full" : ""}`} content={p.o.message} data-testid="occurrence-message">
            <Show when={p.o.kind === "log" && p.o.facility}>
              <span data-testid="occurrence-facility" class="mr-2 font-data text-[11px] text-faint">{p.o.facility}</span>
            </Show>
            <Message text={p.o.message} />
          </Tooltip>
        </button>
        {/* A rule's event names the rule and carries the alarm it moved (#951):
            beside the row's button, never inside it. */}
        <Show when={p.o.rule}>{(r) => <RuleLink name={r().name} id={r().id} noId={r().noId} />}</Show>
        {/* Where it came from (#2864): the driver and listener or poll that
            caught it, and the managing component when fanned. A rule's event is named by
            its RuleLink above, so the mark would say it twice. */}
        <Show when={!p.o.rule}><ValueOrigin quiet origin={p.o.valueOrigin} /></Show>
        <UpstreamLink of={p.o.upstream} />
        <Show when={p.o.alarm}>{(a) => timelines.button(a().id, p.o.message)}</Show>
      </div>
      <Show when={open()}>
        <div id={detailId} data-testid="occurrence-detail" class={["flex min-w-0 flex-col gap-1.5 pl-[4.5rem] text-[12px]", { "@max-2xl:pl-0": p.wraps }]}>
          <p class="whitespace-pre-wrap text-sm text-base-content/85 [overflow-wrap:anywhere]">{p.o.message}</p>
          <ValueOriginLine origin={p.o.valueOrigin} />
          <RelatedList related={p.o.related} />
          <Show when={facts().length}>
            <dl class="flex flex-wrap gap-x-4 gap-y-0.5 text-[11px] text-muted">
              <For each={facts()}>
                {([k, v]) => (
                  <div class="flex gap-1">
                    <dt class="text-faint">{k}</dt>
                    <dd class="font-data [overflow-wrap:anywhere]">{v}</dd>
                  </div>
                )}
              </For>
            </dl>
          </Show>
          <Show when={attrs()}>
            <div class="flex flex-col gap-0.5">
              <span class="text-[10px] uppercase tracking-wide text-faint">attributes</span>
              <pre class="overflow-x-auto rounded-md bg-base-200/60 px-2 py-1.5 font-data text-[11px] text-base-content/70">{attrs()}</pre>
            </div>
          </Show>
          <Show when={labels()}>
            <div class="flex flex-col gap-0.5">
              <span class="text-[10px] uppercase tracking-wide text-faint">labels</span>
              <pre class="overflow-x-auto rounded-md bg-base-200/40 px-2 py-1.5 font-data text-[11px] text-muted">{labels()}</pre>
            </div>
          </Show>
        </div>
      </Show>
      <Show when={p.o.alarm && timelines.isOpen(p.o.alarm.id)}>
        <div class="pl-[4.5rem]">
          <AlarmTimeline component={p.o.alarm!.component} alarmId={p.o.alarm!.id} id={timelines.panelId(p.o.alarm!.id)} label={timelines.label(p.o.message)} />
        </div>
      </Show>
    </li>
  );
}
