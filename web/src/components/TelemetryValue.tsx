import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Time from "./Time";
import Tooltip from "./ui/Tooltip";
import { ActivityIcon, Clock, ToggleIcon } from "./icons";
import { missingWords } from "../lib/component_instances";
import { rel } from "../lib/format";
import { spanWords, staleness, type Lane, type TelemetryItem } from "../lib/telemetry";
import { formatValue } from "../lib/value_format";

// The cells a Telemetry value reads in (#3093), shared by the list and the
// value drawer (#3095): its kind icon, the value as the console formats it,
// and when collection last observed it.

// The kind icon: a property's toggle, a metric's pulse. A hover names the
// kind; a screen reader reads it as text, so the icon is no tab stop.
export function KindIcon(p: { lane: Lane; probe?: boolean }): JSX.Element {
  const word = () => (p.probe ? "property, a probe's result" : p.lane);
  return (
    <Tooltip
      as="span"
      data-testid="kind-icon"
      data-kind={p.lane}
      class="inline-flex flex-none items-center text-faint"
      content={p.lane === "property" ? "Property: a state it is in, recorded when it changes" : "Metric: a measurement, sampled on every poll"}
    >
      <span aria-hidden="true" class="inline-flex">{p.lane === "property" ? <ToggleIcon size={13} /> : <ActivityIcon size={13} />}</span>
      <span class="sr-only">{word()}</span>
    </Tooltip>
  );
}

// A value as the console reads it (lib/value_format): no freshness dot (Last
// observed says that); a muted "default" tag after it where the contract's
// default stands in; dimmed while its instance is missing.
export function ValueCell(p: { item: TelemetryItem }): JSX.Element {
  const f = () => formatValue(p.item.value, p.item.unit);
  const raw = () => (typeof p.item.value === "number" && f().text !== String(p.item.value) ? String(p.item.value) : undefined);
  return (
    <span data-testid="value" class={["inline-flex items-baseline gap-1.5 whitespace-nowrap font-data text-xs", { "opacity-50": p.item.presence === "missing" }]}>
      {/* A rounded number keeps its raw value one hover or focus away (#1550). */}
      <Show when={raw()} fallback={<span class="tabular-nums">{f().text}<Show when={f().unit === "%"}>%</Show></span>}>
        {(r) => (
          <Tooltip as="span" tabIndex={0} data-testid="value-raw" class="tabular-nums" content={r()}>
            {f().text}<Show when={f().unit === "%"}>%</Show>
          </Tooltip>
        )}
      </Show>
      <Show when={f().unit && f().unit !== "%"}>
        <span class="text-faint">{f().unit}</span>
      </Show>
      <Show when={p.item.isDefault}>
        <Tooltip as="span" tabIndex={0} data-testid="default-tag" class="font-sans text-[10px] text-faint" content="The component has not reported this; its contract's default stands in.">
          default
        </Tooltip>
      </Show>
    </span>
  );
}

// The Last observed cell: the age, plain while fresh; warning-toned with a
// trailing clock once stale; muted, with a note, where the read carries only
// when the value was stored; a trailing "missing" for a missing instance.
export function Observed(p: { item?: TelemetryItem; now: number }): JSX.Element {
  const st = () => (p.item ? staleness(p.item, p.now) : undefined);
  // A fresh observation can land a moment ahead of the page's clock tick.
  const iso = () => {
    const r = p.item?.observed.at;
    return r && Date.parse(r) > p.now ? new Date(p.now).toISOString() : r;
  };
  return (
    <Show when={iso()} fallback={
      <Show when={st()} fallback={<span data-testid="observed-none" class="text-faint">-</span>}>
        {(s) => (
          <Tooltip as="span" tabIndex={0} data-testid="stale-marker" class="inline-flex items-center gap-1 text-warning" aria-label={`Stale. ${s().why}`} content={s().why}>
            stale
            <Clock size={12} />
          </Tooltip>
        )}
      </Show>
    }>
      {(at) => (
        <span class="inline-flex items-center gap-1.5">
          <Show
            when={st()}
            fallback={
              <Show when={p.item!.observed.exact} fallback={
                <Tooltip as="span" tabIndex={0} data-testid="observed-inexact" class="text-faint" content={`Last changed ${spanWords(p.now - Date.parse(at()))} ago; this read does not say when it was last observed.`}>
                  {rel(at(), p.now)}
                </Tooltip>
              }>
                <Time iso={at()} now={p.now} />
              </Show>
            }
          >
            {(s) => (
              <Tooltip as="span" tabIndex={0} data-testid="stale-marker" class="inline-flex items-center gap-1 text-warning" aria-label={`${rel(at(), p.now)}, stale. ${s().why}`} content={s().why}>
                {rel(at(), p.now)}
                <Clock size={12} />
              </Tooltip>
            )}
          </Show>
          <Show when={p.item!.presence === "missing" && p.item!.cell}>
            {(c) => (
              <Tooltip as="span" tabIndex={0} data-testid="missing-tag" class="text-[10px] text-faint" content={missingWords(c(), p.now)}>
                missing
              </Tooltip>
            )}
          </Show>
        </span>
      )}
    </Show>
  );
}
