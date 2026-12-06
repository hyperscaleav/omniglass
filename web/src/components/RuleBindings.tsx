import { For, Show, createMemo, createSignal, type JSX } from "solid-js";
import { A } from "@solidjs/router";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import CatalogRef from "./CatalogRef";
import Picker, { type PickerOption } from "./ui/Picker";
import SegmentedControl from "./ui/SegmentedControl";
import { Plus, RefreshCw, Trash, X } from "./icons";
import Tooltip from "./ui/Tooltip";
import { useMe, can, canFleet } from "../lib/auth";
import { describeError } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { confirmAction } from "../lib/confirm";
import { catalogAddress, type CatalogNameRef } from "../lib/catalog_key";
import { PRODUCTS_KEY, listProducts } from "../lib/products";
import { STANDARDS_KEY, listStandards } from "../lib/standards";
import { COMPONENTS_KEY, listComponents } from "../lib/components";
import { SYSTEMS_KEY, listSystems } from "../lib/systems";
import { placeOf } from "../lib/rule_form";
import {
  BINDINGS_PREFIX,
  EFFECTIVE_PREFIX,
  ENTITIES,
  KINDS,
  bindBody,
  bindRule,
  bindingWords,
  bindingsKey,
  listBindings,
  unbindRule,
  type EntityKind,
  type PointKind,
  type RuleBinding,
  type RuleKind,
} from "../lib/rule_bindings";

// RuleBindings is a rule's bindings (#3257): where it applies. A component
// rule binds to products (every component built from one) and components, a
// system rule to standards (every system built to one) and systems; each row
// says what the binding names and what it overrides. Binding and unbinding
// happen here, each point on its own permission (rule:read and update on what
// it names; a product or standard reaches past any one scope, so it takes an
// all-scope grant). Overrides are edited where they apply, on the entity's
// effective rules, so this list reads them and the editor is in one place.
//
// One component for every kind (lib/rule_bindings KINDS): the event and calc
// rule blades, and a system event rule's row on its standard, mount it.
export const BINDING_HINTS = {
  bindings:
    "Where the rule applies. A binding to a product evaluates it on every component built from it, one to a standard on every system built to it; a binding to one component or system may override its fields, and the most specific binding wins. A rule bound nowhere evaluates nothing.",
  shipped: "Shipped with Omniglass: it takes overrides where it applies, and is disabled rather than removed.",
} as const;

export const POINT_WORDS: Record<PointKind, string> = {
  product: "product",
  component: "component",
  transport: "transport",
  standard: "standard",
  system: "system",
};

// The pickers' sources, one query each, shared with the rest of the console.
function usePointOptions(point: () => EntityKind | null) {
  const products = useQuery(() => ({ queryKey: PRODUCTS_KEY, queryFn: listProducts, enabled: point() === "product" }));
  const standards = useQuery(() => ({ queryKey: STANDARDS_KEY, queryFn: listStandards, enabled: point() === "standard" }));
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents, enabled: point() === "component" }));
  const systems = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems, enabled: point() === "system" }));
  return createMemo<PickerOption[]>(() => {
    switch (point()) {
      case "product":
        return (products.data ?? []).map((r) => ({ value: r.name, label: entityLabel(r), detail: catalogAddress(r) }));
      case "standard":
        return (standards.data ?? []).map((r) => ({ value: r.name, label: entityLabel(r), detail: catalogAddress(r) }));
      case "component":
        return (components.data ?? []).map((c) => ({ value: c.id, label: entityLabel(c), detail: placeOf(c) }));
      case "system":
        return (systems.data ?? []).map((s) => ({ value: s.id, label: entityLabel(s), detail: s.path || s.name }));
      default:
        return [];
    }
  });
}

// PointRef names what a binding names, linked where it can be opened: a
// product or standard to its catalog row, a component or system to its page
// when the name reaches exactly one the reader can see.
export function PointRef(p: { point: PointKind; name: string }): JSX.Element {
  const components = useQuery(() => ({ queryKey: COMPONENTS_KEY, queryFn: listComponents, enabled: p.point === "component" }));
  const systems = useQuery(() => ({ queryKey: SYSTEMS_KEY, queryFn: listSystems, enabled: p.point === "system" }));
  const fleetHit = () => {
    const rows: { id: string; name: string; label?: string }[] = p.point === "component" ? (components.data ?? []) : p.point === "system" ? (systems.data ?? []) : [];
    const hits = rows.filter((r) => r.name === p.name);
    return hits.length === 1 ? hits[0] : undefined;
  };
  if (p.point === "product" || p.point === "standard") return <CatalogRef kind={p.point} name={p.name} />;
  return (
    <Show when={fleetHit()} fallback={<span class="font-data">{p.name}</span>}>
      {(r) => <A href={`/${p.point === "component" ? "components" : "systems"}/${r().id}`} class="text-primary underline-offset-2 hover:underline">{entityLabel(r())}</A>}
    </Show>
  );
}

// useBindAllowed says which points the caller may bind a kind's rule to.
export function useBindAllowed(kind: () => RuleKind): () => EntityKind[] {
  const me = useMe();
  return () => {
    if (!can(me.data, "rule", "read")) return [];
    return KINDS[kind()].points.filter((pt) => (ENTITIES[pt].fleet ? canFleet(me.data, pt, "update") : can(me.data, pt, "update")));
  };
}

// The caches a binding write moves: every bindings list and effective read,
// the standards' rules panel, and the rule lists' live counts.
export function invalidateRuleReads(qc: ReturnType<typeof useQueryClient>) {
  return Promise.all([
    qc.invalidateQueries({ queryKey: [...BINDINGS_PREFIX] }),
    qc.invalidateQueries({ queryKey: [...EFFECTIVE_PREFIX] }),
    qc.invalidateQueries({ queryKey: ["event_rules"] }),
    qc.invalidateQueries({ queryKey: ["calc_rules"] }),
  ]);
}

export default function RuleBindings(p: { kind: RuleKind; rule: CatalogNameRef; label?: string }): JSX.Element {
  const qc = useQueryClient();
  const q = useQuery(() => ({ queryKey: bindingsKey(p.kind, p.rule), queryFn: () => listBindings(p.kind, p.rule) }));
  const rows = createMemo(() => q.data ?? []);
  const allowed = useBindAllowed(() => p.kind);
  const cfg = () => KINDS[p.kind];

  const [open, setOpen] = createSignal(false);
  const [point, setPoint] = createSignal<EntityKind>(KINDS[p.kind].points[0]);
  const [target, setTarget] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const options = usePointOptions(() => (open() ? point() : null));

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
      await invalidateRuleReads(qc);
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
      await invalidateRuleReads(qc);
    } catch (e) {
      setErr(describeError(e));
    }
  }
  const canUnbind = (b: RuleBinding) => !b.official && b.point !== "transport" && allowed().includes(b.point as EntityKind);

  return (
    <section class="flex flex-col gap-2" aria-label="Bindings" data-testid="rule-bindings">
      <Eyebrow
        label={`Bound to${q.data ? ` (${rows().length})` : ""}`}
        hint={BINDING_HINTS.bindings}
        right={
          <Show when={allowed().length > 0 && !open() && rows().length > 0}>
            <Button size="xs" intent="quiet" icon={Plus} onClick={begin}>Bind</Button>
          </Show>
        }
      />
      <Show when={q.isPending}><span class="text-[12px] text-faint">Loading…</span></Show>
      <Show when={q.error}>
        <div role="alert" class="alert alert-error alert-soft flex items-center py-1.5 text-xs">
          <span>Its bindings did not load: {describeError(q.error)}</span>
          <Button size="xs" intent="quiet" icon={RefreshCw} class="ml-auto" onClick={() => void q.refetch()}>Retry</Button>
        </div>
      </Show>
      <Show when={q.isSuccess && rows().length === 0}>
        <div class="flex flex-col items-start gap-1.5 rounded-box border border-dashed border-base-300 p-3 text-[12px]" data-testid="bindings-empty">
          <span class="text-muted">
            Bound nowhere, so it evaluates nothing. Bind it to a {cfg().points[0]} to cover every {cfg().points[1]} {cfg().points[0] === "product" ? "built from it" : "built to it"}, or to one {cfg().points[1]}.
          </span>
          <Show when={allowed().length > 0 && !open()}>
            <Button size="xs" intent="action" icon={Plus} onClick={begin}>Bind</Button>
          </Show>
        </div>
      </Show>
      <Show when={rows().length > 0}>
        <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
          <For each={rows()}>
            {(b) => (
              <li class="flex items-center gap-2 px-3 py-1.5 text-sm" data-testid={`binding-${b.address}`}>
                <span class="badge badge-ghost badge-sm w-20 shrink-0 justify-center">{POINT_WORDS[b.point]}</span>
                <span class="flex min-w-0 flex-1 flex-col">
                  <span class="truncate"><PointRef point={b.point} name={b.name} /></span>
                  <span class="truncate text-[11px] text-faint" classList={{ "text-muted": Object.keys(b.overrides).length > 0 }}>{bindingWords(p.kind, b.overrides)}</span>
                </span>
                <Show when={b.official}>
                  <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-sm shrink-0" content={BINDING_HINTS.shipped}>shipped</Tooltip>
                </Show>
                <Show when={canUnbind(b)}>
                  <Button square size="xs" icon={Trash} label={`Unbind from ${POINT_WORDS[b.point]} ${b.name}`} title="Unbind" onClick={() => void unbind(b)} />
                </Show>
              </li>
            )}
          </For>
        </ul>
      </Show>
      <Show when={open()}>
        <div class="flex flex-col gap-2 rounded-box border border-base-300 p-2.5" data-testid="bind-form">
          <Show when={allowed().length > 1}>
            <SegmentedControl
              label="Bind to"
              size="xs"
              options={allowed().map((pt) => ({ value: pt, label: pt === "product" ? "A product" : pt === "standard" ? "A standard" : `One ${pt}` }))}
              value={point()}
              onChange={(v) => { setPoint(v as EntityKind); setTarget(null); }}
            />
          </Show>
          <Picker
            options={options()}
            value={target()}
            onChange={setTarget}
            aria-label={`Bind to ${point()}`}
            placeholder={`Type to find a ${point()}…`}
            emptyText={`No ${point()} you can bind to.`}
          />
          <div class="flex items-center justify-end gap-1.5">
            <Button size="xs" icon={X} onClick={() => { setOpen(false); setErr(null); }}>Cancel</Button>
            <Button size="xs" intent="action" icon={Plus} loading={busy()} onClick={() => void bind()}>Bind</Button>
          </div>
        </div>
      </Show>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
    </section>
  );
}
