import { For, Show, createMemo, createSignal } from "solid-js";
import { canFleet, useMe } from "../lib/auth";
import type { JSX } from "@solidjs/web";

import { revalidate } from "@solidjs/router";
import { useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import LoadFailed from "./LoadFailed";
import type { Listed } from "./ListProblems";
import EntityLink from "./EntityLink";
import Picker, { type PickerOption } from "./ui/Picker";
import SegmentedControl from "./ui/SegmentedControl";
import { Plus, Trash, X } from "./icons";
import Tooltip from "./ui/Tooltip";
import { FLEET_ALARMS_PREFIX } from "../lib/alarms";
import { describeError } from "../lib/format";
import { SYSTEM_HEALTH_PREFIX } from "../lib/health";
import { entityLabel } from "../lib/entities";
import { confirmAction } from "../lib/confirm";
import { catalogAddress, type CatalogNameRef } from "../lib/catalog_key";
import { productsQuery } from "../lib/products";
import { standardsQuery } from "../lib/standards";
import { componentsQuery } from "../lib/components";
import { systemsQuery } from "../lib/systems";
import { transportsQuery } from "../lib/endpoints";
import { placeOf } from "../lib/rule_form";
import {
  BINDINGS_PREFIX,
  EFFECTIVE_PREFIX,
  ENTITIES,
  KINDS,
  an,
  bindBody,
  boundNowhereWords,
  bindRule,
  bindingWords,
  bindOptionsQuery,
  bindingsQuery,
  unbindRule,
  type EntityKind,
  type PointKind,
  type RuleBinding,
  type RuleKind,
} from "../lib/rule_bindings";
import { withBase } from "../lib/base";

// RuleBindings is a rule's bindings (#3257): where it applies. A component
// rule binds to products (every component built from one) and components, an
// event rule to transports too (every component with an endpoint on one), a
// system rule to standards (every system built to one) and systems; each row
// says what the binding names and what it overrides. Binding and unbinding
// happen here, offered exactly where the server says the caller may: the
// list's bind_points, each binding's actions, and for one component or system
// only the rows whose own actions say update. Overrides are edited where they
// apply, on the entity's effective rules, so this list reads them and the
// editor is in one place.
//
// One component for every kind (lib/rule_bindings KINDS): the event and calc
// rule blades, and a system event rule's row on its standard, mount it.
export const BINDING_HINTS = {
  bindings:
    "Where the rule applies. A binding to a product evaluates it on every component built from it, one to a transport on every component with an endpoint on it, one to a standard on every system built to it, and a rule that ships may be bound to every system; a binding to one component or system may override its fields, and the most specific binding wins. A rule bound nowhere evaluates nothing.",
  shipped: "Shipped with Omniglass: it takes overrides where it applies, and is disabled rather than removed.",
} as const;

export const POINT_WORDS: Record<PointKind, string> = {
  product: "product",
  component: "component",
  transport: "transport",
  standard: "standard",
  system: "system",
  platform: "every system",
};

// The rows a point names, one query each, shared with the rest of the
// console: the picker's labels and what a binding's point links to, both
// found by uuid. Which rows the picker offers is the bind-options view's
// answer alone.
type PointRow = { id: string; label: string; detail: string; address: string };

function usePointRows(point: () => PointKind | null) {
  const products = useRead(productsQuery, () => point() === "product" && ([] as const));
  const standards = useRead(standardsQuery, () => point() === "standard" && ([] as const));
  const components = useRead(componentsQuery, () => point() === "component" && ([] as const));
  const systems = useRead(systemsQuery, () => point() === "system" && ([] as const));
  const transports = useRead(transportsQuery, () => point() === "transport" && ([] as const));
  const catalog = (r: { id: string; name: string; namespace: string; label?: string }): PointRow =>
    ({ id: r.id, label: entityLabel(r), detail: catalogAddress(r), address: catalogAddress(r) });
  const fleet = (r: { id: string; name: string; label?: string }, detail: string): PointRow =>
    ({ id: r.id, label: entityLabel(r), detail, address: r.id });
  const rows = createMemo<PointRow[]>(() => {
    switch (point()) {
      case "product":
        return (products.data ?? []).map(catalog);
      case "standard":
        return (standards.data ?? []).map(catalog);
      case "component":
        return (components.data ?? []).map((c) => fleet(c, placeOf(c)));
      case "system":
        return (systems.data ?? []).map((x) => fleet(x, x.path || x.name));
      // A transport is a code registry row, found by its name.
      case "transport":
        return (transports.data ?? []).map((t) => ({ id: t.name, label: t.name, detail: t.description, address: t.name }));
      default:
        return [];
    }
  });
  const read = () => {
    switch (point()) {
      case "product":
        return products;
      case "standard":
        return standards;
      case "component":
        return components;
      case "system":
        return systems;
      case "transport":
        return transports;
    }
  };
  return { rows, read };
}

// PointRef names what a binding names by its point's uuid, linked where it
// can be opened: a product or standard to its catalog row, a component or
// system to its page. A point the reader cannot list reads as its name.
export function PointRef(p: { point: PointKind; id?: string; name: string }): JSX.Element {
  const { rows } = usePointRows(() => p.point);
  const row = () => rows().find((r) => r.id === p.id);
  if (p.point === "platform") return <span>{POINT_WORDS.platform}</span>;
  return (
    <Show when={row()} fallback={<span class="font-data">{p.name}</span>}>
      {(r) => (
        <Show
          when={p.point !== "transport" && ENTITIES[p.point as EntityKind].broad}
          fallback={<a href={withBase(`/${p.point}s/${r().id}`)} class="text-primary underline-offset-2 hover:underline">{r().label}</a>}
        >
          <EntityLink kind={p.point as "product" | "standard"} entity={{ name: r().address, label: r().label }} />
        </Show>
      )}
    </Show>
  );
}

// The caches a binding write moves: every bindings list and effective read,
// the standards' rules panel, and the rule lists' live counts. A binding opens
// and clears alarms, and those move health, so both are read again too.
export function invalidateRuleReads() {
  return revalidate([BINDINGS_PREFIX, EFFECTIVE_PREFIX, "event_rules", "calc_rules", SYSTEM_HEALTH_PREFIX, FLEET_ALARMS_PREFIX]);
}

export default function RuleBindings(p: { kind: RuleKind; rule: CatalogNameRef; label?: string }): JSX.Element {
  const q = useRead(bindingsQuery, () => [p.kind, p.rule.namespace, p.rule.name] as const);
  const rows = createMemo(() => q.data?.bindings ?? []);
  // The server says where the caller may bind; the list never works it out.
  const allowed = () => q.data?.bindPoints ?? [];

  const [open, setOpen] = createSignal(false);
  const [point, setPoint] = createSignal<PointKind>(KINDS[p.kind].points[0]);
  const [target, setTarget] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const { rows: pointRows, read: pointRead } = usePointRows(() => (open() ? point() : null));
  // The picker offers only the points the view says: the rule fits them, by
  // its bind's own fit, and the caller may bind there.
  const offered = useRead(bindOptionsQuery, () => open() && ([p.kind, p.rule.namespace, p.rule.name, point()] as const));
  const options = createMemo<PickerOption[]>(() => {
    const ids = new Set(offered.data ?? []);
    return pointRows().filter((r) => ids.has(r.id)).map((r) => ({ value: r.id, label: r.label, detail: r.detail }));
  });

  const lists = (): Listed[] => {
    const read = pointRead();
    const what = `${POINT_WORDS[point()]}s`;
    return read ? [[what, offered], [what, read]] : [[what, offered]];
  };

  const begin = () => {
    setOpen(true);
    setErr(null);
    setTarget(null);
    if (!allowed().includes(point())) setPoint(allowed()[0]);
  };
  async function bind() {
    const t = target();
    if (!t) { setErr(`Pick a ${point()} to bind it to.`); return; }
    setBusy(true);
    setErr(null);
    try {
      await bindRule(p.kind, p.rule, bindBody(point(), t));
      setOpen(false);
      await invalidateRuleReads();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  async function unbind(b: RuleBinding) {
    const who = entityLabel({ name: p.rule.name, label: p.label });
    const where = `${POINT_WORDS[b.point]} ${b.name}`;
    const ok = await confirmAction({
      title: `Unbind ${who} from ${where}?`,
      body: "It stops evaluating there and its open alarms there clear, unless another binding still reaches. The rule stays in the catalog.",
      confirmLabel: "Unbind",
      tone: "danger",
    });
    if (!ok) return;
    setErr(null);
    try {
      await unbindRule(p.kind, p.rule, b.id);
      await invalidateRuleReads();
    } catch (e) {
      setErr(describeError(e));
    }
  }
  const canUnbind = (b: RuleBinding) => b.actions.includes("delete");
  // What every row shares (its point, that it shipped) is said once, under
  // the list, not row by row.
  const allShipped = () => rows().length > 1 && rows().every((b) => b.official);
  const onePoint = () => (rows().length > 1 && rows().every((b) => b.point === rows()[0].point) ? rows()[0].point : undefined);
  const me = useMe();
  // The list holds only the bindings the reader may read (#4100).
  const counted = () => canFleet(me.data, "component", "read") && canFleet(me.data, "system", "read");
  const sharedWords = () => {
    const pt = onePoint();
    const parts = [pt ? `Each on ${an(POINT_WORDS[pt])}` : "", allShipped() ? (pt ? "shipped with the platform" : "Each shipped with the platform") : ""].filter(Boolean);
    return parts.length ? `${parts.join(", ")}.` : "";
  };

  return (
    <section class="flex flex-col gap-2" aria-label="Bindings" data-testid="rule-bindings">
      <Eyebrow
        label={`Bound to${q.data && counted() ? ` (${rows().length})` : ""}`}
        hint={BINDING_HINTS.bindings}
        right={
          <Show when={allowed().length > 0 && !open() && rows().length > 0}>
            <Button size="xs" intent="quiet" icon={Plus} onClick={begin}>Bind</Button>
          </Show>
        }
      />
      <Show when={q.isPending}><span class="text-[12px] text-faint">Loading…</span></Show>
      <Show when={q.error}>
        <LoadFailed what="its bindings" error={q.error} retrying={q.isFetching} onRetry={() => void q.refetch()} />
      </Show>
      <Show when={q.isSuccess && rows().length === 0}>
        <div class="flex flex-col items-start gap-1.5 rounded-box border border-dashed border-base-300 p-3 text-[12px]" data-testid="bindings-empty">
          <span class="text-muted">{boundNowhereWords(p.kind, counted(), allowed().length > 0)}</span>
          <Show when={allowed().length > 0 && !open()}>
            <Button size="xs" intent="quiet" icon={Plus} onClick={begin}>Bind</Button>
          </Show>
        </div>
      </Show>
      <Show when={rows().length > 0}>
        <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
          <For each={rows()}>
            {(b) => (
              <li class="flex items-center gap-2 px-3 py-1.5 text-sm" data-testid={`binding-${b.address}`}>
                {/* Every system is a point with no name of its own, so it is said once. */}
                <Show when={!onePoint() && b.point !== "platform"}>
                  <span class="badge badge-ghost badge-sm w-20 shrink-0 justify-center">{POINT_WORDS[b.point]}</span>
                </Show>
                <span class="flex min-w-0 flex-1 flex-col">
                  <span class="truncate"><PointRef point={b.point} id={b.pointId} name={b.name} /></span>
                  <Show when={bindingWords(b.overrides)}>{(w) => <span class="truncate text-[11px] text-muted">{w()}</span>}</Show>
                </span>
                <Show when={b.official && !allShipped()}>
                  <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-sm shrink-0" content={BINDING_HINTS.shipped}>shipped</Tooltip>
                </Show>
                <Show when={canUnbind(b)}>
                  <Button square size="xs" icon={Trash} label={`Unbind from ${POINT_WORDS[b.point]} ${b.name}`} title="Unbind" onClick={() => void unbind(b)} />
                </Show>
              </li>
            )}
          </For>
        </ul>
        <Show when={sharedWords()}>
          {(w) => (
            <Tooltip as="span" tabIndex={0} data-testid="bindings-shared" class="self-start text-[11px] text-faint" content={allShipped() ? BINDING_HINTS.shipped : undefined}>{w()}</Tooltip>
          )}
        </Show>
      </Show>
      <Show when={open()}>
        <div class="flex flex-col gap-2 rounded-box border border-base-300 p-2.5" data-testid="bind-form">
          <Show when={allowed().length > 1}>
            <SegmentedControl
              label="Bind to"
              size="xs"
              options={allowed().map((pt) => ({ value: pt, label: ENTITIES[pt].choice }))}
              value={point()}
              onChange={(v) => { setPoint(v as PointKind); setTarget(null); }}
            />
          </Show>
          <Picker
            options={options()}
            read={lists()}
            value={target()}
            onChange={setTarget}
            aria-label={`Bind to ${point()}`}
            placeholder={`Type to find a ${point()}…`}
            emptyText={`No ${point()} this rule fits that you may bind it to.`}
          />
          <div class="flex items-center justify-end gap-1.5">
            <Button reads size="xs" icon={X} onClick={() => { setOpen(false); setErr(null); }}>Cancel</Button>
            <Button size="xs" intent="action" icon={Plus} loading={busy()} onClick={() => void bind()}>Bind</Button>
          </div>
        </div>
      </Show>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
    </section>
  );
}
