// The rows both property widgets draw (#1832), grouped under the device they
// belong to, and each row's end: when its value was last seen, and the menu
// the Telemetry list has for a value (Source, History, Alarm on this).
import { Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "../../lib/base";

import KeyedFor from "../KeyedFor";
import { rowMenuGroups } from "../TelemetryTab";
import { Clock, MoreHorizontal } from "../icons";
import Menu from "../ui/Menu";
import Tooltip from "../ui/Tooltip";
import { canFleet, useMe } from "../../lib/auth";
import { ageShort, rel } from "../../lib/format";
import type { PropertyRow } from "../../lib/property_series";
import { useRead } from "../../lib/read";
import { alarmOnThisHref } from "../../lib/rule_form";
import { FACTS_LIVE_DEVICES, factsFor, valueFactsLive, valueFactsOnce, type ValueFacts } from "../../lib/value_facts";
import { resolveAddress, valueAddress } from "../../lib/value_drawer";
import type { PropertyWords } from "./PropertyWidget";

export type RowExtras = { name: JSX.Element; seen: JSX.Element; menu: JSX.Element };

export default function PropertyRows(props: {
  rows: PropertyRow[];
  kind: "component" | "system";
  words: PropertyWords;
  // The server's clock, which an age is counted to.
  now: number;
  class: string;
  // Rows that draw over one time axis are not indented, only their names.
  flush?: boolean;
  row: (row: () => PropertyRow, extras: RowExtras) => JSX.Element;
}): JSX.Element {
  const groups = createMemo(() => {
    const by = new Map<string, PropertyRow[]>();
    for (const r of props.rows) by.set(r.entity, [...(by.get(r.entity) ?? []), r]);
    return [...by].map(([id, rows]) => ({ id, rows }));
  });
  return (
    <ul class={props.class}>
      <KeyedFor each={groups()} by={(g) => g.id}>
        {(group, index) => <Group id={group().id} live={index() < FACTS_LIVE_DEVICES} rows={group().rows} kind={props.kind} words={props.words} now={props.now} flush={props.flush} row={props.row} />}
      </KeyedFor>
    </ul>
  );
}

function Group(props: {
  id: string;
  // Whether this device reads its facts on opening and follows them. One past
  // the bound reads them once, when a pointer or the focus reaches it.
  live: boolean;
  rows: PropertyRow[];
  kind: "component" | "system";
  words: PropertyWords;
  now: number;
  flush?: boolean;
  row: (row: () => PropertyRow, extras: RowExtras) => JSX.Element;
}): JSX.Element {
  const [asked, setAsked] = createSignal(false);
  const live = useRead(valueFactsLive, () => props.live && ([props.kind, props.id] as const), { keepPrevious: true });
  const once = useRead(valueFactsOnce, () => !props.live && asked() && ([props.kind, props.id] as const), { keepPrevious: true });
  const facts = () => (props.live ? live.data : once.data);
  const ask = () => setAsked(true);
  // A device with one value needs no heading: its name is the row's.
  const headed = () => props.rows.length > 1 || props.rows.some((r) => r.instance);
  const several = () => new Set(props.rows.map((r) => r.key)).size > 1;
  const name = (r: PropertyRow) => (headed() ? r.instance || props.words.label(r.key) : props.words.name(r));
  // With several keys, a key with instances is a group of its own, named once
  // above them. A key with none is a row beside the groups, never under one.
  const grouped = (r: PropertyRow) => several() && !!r.instance;
  const entries = createMemo(() => {
    const by = new Map<string, { id: string; key: string; rows: PropertyRow[]; grouped: boolean }>();
    for (const r of props.rows) {
      const id = grouped(r) ? `key:${r.key}` : r.id;
      by.set(id, { id, key: r.key, grouped: grouped(r), rows: [...(by.get(id)?.rows ?? []), r] });
    }
    return [...by.values()];
  });
  const indent = (r: PropertyRow) => {
    if (!props.flush) return grouped(r) ? "pl-3" : "";
    return grouped(r) ? "pl-6" : headed() ? "pl-3" : "";
  };
  const row = (r: () => PropertyRow) =>
    props.row(r, {
      name: <span data-testid="property-name" class={["min-w-0 [overflow-wrap:anywhere]", indent(r()), grouped(r()) ? "text-muted" : ""]}>{name(r())}</span>,
      seen: <Seen facts={facts()} row={r()} now={props.now} lazy={!props.live} />,
      menu: <RowMenu facts={facts()} row={r()} kind={props.kind} label={`${r().label}, ${props.words.label(r().key)}`} />,
    });
  return (
    <li class="flex min-w-0 flex-col gap-1" onPointerEnter={ask} onFocusIn={ask}>
      <Show when={headed()}>
        <span data-testid="property-group" class="min-w-0 pt-1 text-sm font-medium [overflow-wrap:anywhere]">{props.rows[0].name}</span>
      </Show>
      <ul class={["flex min-w-0 flex-col divide-y divide-base-content/10", headed() && !props.flush ? "pl-3" : ""]}>
        <KeyedFor each={entries()} by={(e) => e.id}>
          {(entry) => (
            <Show when={entry().grouped} fallback={row(() => entry().rows[0])}>
              <li data-testid="property-key-group" class="flex min-w-0 flex-col">
                <span data-testid="property-key" class={["pt-1.5 text-sm", props.flush ? "pl-3" : ""]}>{props.words.label(entry().key)}</span>
                <ul class="flex min-w-0 flex-col divide-y divide-base-content/10">
                  <KeyedFor each={entry().rows} by={(r) => r.id}>
                    {(r) => row(r)}
                  </KeyedFor>
                </ul>
              </li>
            </Show>
          )}
        </KeyedFor>
      </ul>
    </li>
  );
}

// A row's age. On a device read on demand one button stays mounted from the
// ask to the answer, so the focus that asked is not dropped.
function Seen(props: { facts?: ValueFacts; row: PropertyRow; now: number; lazy: boolean }): JSX.Element {
  const at = () => factsFor(props.facts, props.row.key, props.row.instance).seen;
  const now = () => Math.max(props.now, Date.parse(at()!));
  const words = () => (at() ? `seen ${rel(at()!, now())}` : props.facts ? "No age to show" : "Show age and history");
  return (
    <span data-testid="property-seen" class="whitespace-nowrap text-right text-[11px] tabular-nums text-faint">
      <Show when={at() || (props.lazy && props.row.spans.length > 0)}>
        <Tooltip tabIndex={0} class="inline-flex items-center gap-1" content={words()}>
          <span aria-hidden="true" class="inline-flex items-center gap-1">
            <Clock size={11} />
            <Show when={at()}>{ageShort(at()!, now())}</Show>
          </span>
          <span class="sr-only">{words()}</span>
        </Tooltip>
      </Show>
    </span>
  );
}

function RowMenu(props: { facts?: ValueFacts; row: PropertyRow; kind: "component" | "system"; label: string }): JSX.Element {
  const navigate = useNavigate();
  const me = useMe();
  const groups = () => {
    const { item, origin } = factsFor(props.facts, props.row.key, props.row.instance);
    // History is the value's drawer on its page, where the page holds it.
    const items = props.facts?.items ?? [];
    const own = { key: props.row.key, instance: props.row.instance || undefined };
    const address = resolveAddress(items, own) ? own : resolveAddress(items, { key: own.key }) ? { key: own.key } : undefined;
    const target = { key: props.row.key, label: props.row.label, instance: own.instance, item: item ? { ...item, origin } : origin ? ({ origin } as NonNullable<typeof item>) : undefined };
    return rowMenuGroups(target, {
      canAlarm: props.kind === "component" && canFleet(me.data, "rule", "create"),
      canRemove: false,
      onHistory: () => navigate(`/${props.kind}s/${props.row.entity}?tab=telemetry&value=${encodeURIComponent(valueAddress(address!))}`),
      onAlarm: () => navigate(alarmOnThisHref(props.row.key, props.row.entity)),
      onRule: (href) => navigate(href),
      onRemove: () => {},
    }).map((g) => ({ ...g, items: g.items.filter((i) => address || i.testid !== "menu-history") }));
  };
  return (
    <span class="inline-flex w-6 justify-end">
      <Show when={groups().some((g) => g.items.length > 0)}>
        <Menu
          testid="row-menu"
          label={`Actions for ${props.label}`}
          heading={props.label}
          groups={groups()}
          class="relative inline-flex size-6 cursor-pointer items-center justify-center rounded-field text-faint hover:bg-base-content/10 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-primary/60 data-[expanded]:bg-base-content/10"
        >
          <MoreHorizontal size={14} />
        </Menu>
      </Show>
    </span>
  );
}
