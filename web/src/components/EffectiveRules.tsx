import { For, Show, createMemo, createSignal, createUniqueId, type JSX } from "solid-js";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import EntityLink from "./EntityLink";
import SeverityBadge from "./SeverityBadge";
import RuleFields, { RULE_FIELD_HINTS } from "./RuleFields";
import RuleBindings, { invalidateRuleReads } from "./RuleBindings";
import Picker from "./ui/Picker";
import Tooltip from "./ui/Tooltip";
import { ChevronDown, Plus, RefreshCw, Trash, X } from "./icons";
import { describeError } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { confirmAction } from "../lib/confirm";
import {
  ENTITIES,
  KINDS,
  bindBody,
  bindRule,
  bindingFor,
  bindingsKey,
  catalogKey,
  effectiveKey,
  isEvent,
  listBindings,
  listCatalog,
  listEffective,
  overriddenHere,
  patchBinding,
  transportOf,
  unbindRule,
  viaWords,
  type EffectiveRule,
  type EntityKind,
  type EntityRef,
  type RuleKind,
} from "../lib/rule_bindings";

// EffectiveRules is an entity's effective rules (#3257): every rule that
// applies to a product, a component, a standard or a system, as it applies
// there. Each row says how the rule reaches (bound here, through its product
// or standard, through a transport) and how many fields are overridden here;
// opened, it shows the override editor (RuleFields), each field inherited or
// overridden with where it comes from, and the rule's bindings.
//
// One component for every entity and kind: an entity lists its kinds
// (lib/rule_bindings ENTITIES), each a group configured by KINDS. With
// canEdit (the entity's update permission and rule:read, the host decides) an
// author binds a catalog rule here, overrides a field here or unbinds here; a
// reader sees the same rows read-only. The slots (rowActions, rowExtra,
// footer) are how a host adds what is its own, as the standard's rules panel
// adds its catalog authoring and preview.
export type EffectiveRulesSlots = {
  rowActions?: (r: EffectiveRule) => JSX.Element;
  rowExtra?: (r: EffectiveRule) => JSX.Element;
  footer?: (kind: RuleKind) => JSX.Element;
};

const GROUP_HINTS: Record<RuleKind, string> = {
  "component-event": "The event rules evaluated here: each watches one key and, when its criteria hold for their sustain, writes an event and, with a severity, raises an alarm.",
  "component-calc": "The calc rules computed here: each derives a value from others and writes it as a metric or property.",
  "system-event": "The event rules evaluated on the system: each reads its slots together and, with a severity, raises the system's alarm.",
  "system-calc": "The calc rules computed on the system: each folds its members' values into one of its own.",
};

const an = (noun: string) => (/^[aeiou]/.test(noun) ? `an ${noun}` : `a ${noun}`);

const emptyWords = (kind: RuleKind, entity: EntityKind) => {
  const noun = KINDS[kind].noun;
  if (entity === "product") return `No ${noun} is bound to this product. Bind one to evaluate it on every component built from it.`;
  if (entity === "standard") return `No ${noun} is bound to this standard. Bind one to evaluate it on every system built to it.`;
  return `No ${noun} applies here. Bind one to evaluate it on this ${entity} alone.`;
};

// A catalog target for a bind on this entity: a product or standard by its
// address, a component or system by its id.
const targetOf = (e: EntityRef) => (ENTITIES[e.kind].fleet ? `${e.namespace ?? "local"}/${e.id}` : e.id);

export default function EffectiveRules(
  p: {
    entity: EntityRef;
    // The names the entity answers to in a binding (its name; a catalog row also its address).
    names: string[];
    // The product or standard a component or system is bound through, by label.
    parent?: string;
    canEdit: boolean;
    kinds?: RuleKind[];
    testid?: string;
  } & EffectiveRulesSlots,
): JSX.Element {
  const kinds = () => p.kinds ?? ENTITIES[p.entity.kind].kinds;
  return (
    <div class="flex flex-col gap-4" data-testid={p.testid ?? "effective-rules"}>
      <For each={kinds()}>{(k) => <RuleGroup kind={k} {...p} />}</For>
    </div>
  );
}

function RuleGroup(
  p: { kind: RuleKind; entity: EntityRef; names: string[]; parent?: string; canEdit: boolean } & EffectiveRulesSlots,
): JSX.Element {
  const qc = useQueryClient();
  const q = useQuery(() => ({
    queryKey: effectiveKey(p.kind, p.entity.kind, p.entity.id),
    queryFn: () => listEffective(p.kind, p.entity),
    // Overridden inline: a focus refetch would rebuild a row under an edit.
    refetchOnWindowFocus: false,
  }));
  const catalog = useQuery(() => ({ queryKey: catalogKey(p.kind), queryFn: () => listCatalog(p.kind) }));
  // An event or calc rule's effective read carries no label: the catalog's does.
  const labelOf = (r: EffectiveRule) => {
    const c = catalog.data?.find((x) => x.namespace === r.namespace && x.name === r.rule);
    const own = r.label;
    return entityLabel({ name: r.rule, label: own ? own : c?.label });
  };
  const rows = createMemo(() => q.data ?? []);
  const keys = createMemo(() => rows().map((r) => `${r.namespace}/${r.rule}`));
  const byKey = createMemo(() => new Map(rows().map((r) => [`${r.namespace}/${r.rule}`, r])));

  const [adding, setAdding] = createSignal(false);
  const [pick, setPick] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const options = createMemo(() =>
    (catalog.data ?? [])
      .filter((c) => !byKey().has(`${c.namespace}/${c.name}`))
      .map((c) => ({ value: `${c.namespace}/${c.name}`, label: entityLabel(c), detail: `${c.namespace}/${c.name}${c.enabled ? "" : " · disabled"}` })),
  );
  async function bind() {
    const v = pick();
    if (!v) { setErr(`Pick ${an(KINDS[p.kind].noun)} to bind here.`); return; }
    const [namespace, name] = [v.slice(0, v.indexOf("/")), v.slice(v.indexOf("/") + 1)];
    setBusy(true);
    setErr(null);
    try {
      await bindRule(p.kind, { namespace, name }, bindBody(p.entity.kind, targetOf(p.entity)));
      setAdding(false);
      setPick(null);
      await invalidateRuleReads(qc);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <section class="flex flex-col gap-2" aria-label={`${KINDS[p.kind].title} here`} data-testid={`effective-${p.kind}`}>
      <Eyebrow
        label={`${KINDS[p.kind].title}${q.data ? ` (${rows().length})` : ""}`}
        hint={GROUP_HINTS[p.kind]}
        right={
          <Show when={p.canEdit && !adding() && rows().length > 0}>
            <Button size="xs" intent="quiet" icon={Plus} label={`Bind ${an(KINDS[p.kind].noun)} here`} onClick={() => { setAdding(true); setErr(null); }}>Bind a rule</Button>
          </Show>
        }
      />
      <Show when={q.isPending}>
        <div class="h-9 rounded-box border border-base-300 px-3 py-2 text-[12px] text-faint">Loading…</div>
      </Show>
      <Show when={q.error}>
        <div role="alert" class="alert alert-error alert-soft flex items-center py-1.5 text-xs">
          <span>The {KINDS[p.kind].noun}s here did not load: {describeError(q.error)}</span>
          <Button size="xs" intent="quiet" icon={RefreshCw} class="ml-auto" onClick={() => void q.refetch()}>Retry</Button>
        </div>
      </Show>
      <Show when={q.isSuccess && rows().length === 0}>
        <div class="flex flex-wrap items-center gap-2 rounded-box border border-dashed border-base-300 px-3 py-2 text-[12px]" data-testid={`effective-${p.kind}-empty`}>
          <span class="text-muted">{emptyWords(p.kind, p.entity.kind)}</span>
          <Show when={p.canEdit && !adding()}>
            <Button size="xs" intent="quiet" icon={Plus} label={`Bind ${an(KINDS[p.kind].noun)} here`} class="ml-auto" onClick={() => { setAdding(true); setErr(null); }}>Bind a rule</Button>
          </Show>
        </div>
      </Show>
      <Show when={rows().length > 0}>
        <ul class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
          <For each={keys()}>
            {(k) => (
              <Show when={byKey().get(k)}>
                {(r) => <RuleRow rule={r()} label={labelOf(r())} {...p} />}
              </Show>
            )}
          </For>
        </ul>
      </Show>
      <Show when={adding()}>
        <div class="flex flex-col gap-2 rounded-box border border-base-300 p-2.5" data-testid={`bind-here-${p.kind}`}>
          <Picker
            options={options()}
            value={pick()}
            onChange={setPick}
            aria-label={`${KINDS[p.kind].noun} to bind here`}
            placeholder={`Type to find ${an(KINDS[p.kind].noun)}…`}
            emptyText={`Every ${KINDS[p.kind].noun} you can read already applies here.`}
          />
          <div class="flex items-center justify-end gap-1.5">
            <Button size="xs" icon={X} onClick={() => { setAdding(false); setErr(null); }}>Cancel</Button>
            <Button size="xs" intent="action" icon={Plus} loading={busy()} onClick={() => void bind()}>Bind here</Button>
          </div>
        </div>
      </Show>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
      {p.footer?.(p.kind)}
    </section>
  );
}

function RuleRow(
  p: { kind: RuleKind; rule: EffectiveRule; label?: string; entity: EntityRef; names: string[]; parent?: string; canEdit: boolean } & EffectiveRulesSlots,
): JSX.Element {
  const qc = useQueryClient();
  const [open, setOpen] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const panelId = createUniqueId();
  const ref = () => ({ namespace: p.rule.namespace, name: p.rule.rule });
  const here = () => p.entity.kind;
  // The rule's bindings, read once the row opens: the editor writes to the
  // binding at this entity's point, and Unbind here removes it.
  const bindings = useQuery(() => ({ queryKey: bindingsKey(p.kind, ref()), queryFn: () => listBindings(p.kind, ref()), enabled: open() }));
  const mine = () => bindingFor(bindings.data ?? [], here(), p.names);
  const boundHere = () => p.rule.boundVia.includes(here());
  const overridden = () => overriddenHere(p.rule.from, here());
  const label = () => (p.label ? p.label : entityLabel({ name: p.rule.rule, label: p.rule.label }));

  async function write(body: Record<string, unknown>) {
    if (!bindings.data) await bindings.refetch();
    const at = mine();
    if (at) await patchBinding(p.kind, ref(), at.id, body);
    else await bindRule(p.kind, ref(), bindBody(here(), targetOf(p.entity), body));
    await invalidateRuleReads(qc);
  }
  async function unbindHere() {
    const at = mine();
    if (!at) return;
    const ok = await confirmAction({
      title: `Unbind ${label()} here?`,
      body: boundHere() && p.rule.boundVia.length > 1
        ? "Its overrides here go, and it applies as it does through the other binding."
        : "It stops evaluating here, and its open alarms here clear. The rule stays in the catalog.",
      confirmLabel: "Unbind",
      tone: "danger",
    });
    if (!ok) return;
    setErr(null);
    try {
      await unbindRule(p.kind, ref(), at.id);
      await invalidateRuleReads(qc);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  const ruleLink = () => {
    if (p.kind === "system-event") return <span class="break-words">{label()}</span>;
    return <EntityLink kind={p.kind === "component-event" ? "event_rule" : p.kind === "system-calc" ? "system_calc_rule" : "calc_rule"} entity={{ name: `${p.rule.namespace}/${p.rule.rule}`, label: label() }} />;
  };

  return (
    <li class="flex flex-col gap-1.5 px-3 py-2" data-testid={`effective-rule-${p.rule.rule}`}>
      <div class="flex flex-wrap items-center gap-2">
        <span class="flex min-w-48 flex-1 flex-col">
          <span class="text-sm">{ruleLink()}</span>
          <span class="flex min-w-0 flex-wrap items-baseline gap-x-2 text-[11px] text-faint">
            <span class="truncate font-data">{p.rule.rule}</span>
            <span>{isEvent(p.kind) ? "reads" : "writes"} <span class="font-data text-muted">{p.rule.subject || "its slots"}</span></span>
            <span data-testid="rule-via">{viaWords(p.rule.boundVia, here())}</span>
          </span>
        </span>
        <Show when={isEvent(p.kind)}>
          <Show when={p.rule.severity} fallback={<span class="badge badge-sm badge-ghost shrink-0">events only</span>}>
            {(s) => <SeverityBadge name={s()} />}
          </Show>
        </Show>
        <span class={`badge badge-sm shrink-0 ${p.rule.enabled ? "badge-healthy" : "badge-ghost"}`}>{p.rule.enabled ? "enabled" : "disabled"}</span>
        <Show when={overridden() > 0}>
          <Tooltip as="span" tabIndex={0} class="badge badge-sm badge-soft badge-info shrink-0" content="Fields set by this entity's own binding, not inherited">
            {overridden()} overridden here
          </Tooltip>
        </Show>
        {p.rowActions?.(p.rule)}
        <Button
          square
          size="xs"
          icon={ChevronDown}
          label={`${open() ? "Hide" : "Show"} how ${p.rule.rule} applies here`}
          title={open() ? "Hide" : p.canEdit ? "Show and override its fields here" : "Show its fields here"}
          expanded={open()}
          controls={panelId}
          class={open() ? "rotate-180" : ""}
          onClick={() => setOpen(!open())}
        />
      </div>
      <Show when={p.rule.problem}>
        {(m) => <div role="alert" class="alert alert-warning alert-soft py-1 text-xs"><span>Does not compile here, so it evaluates nothing: {m()}</span></div>}
      </Show>
      {p.rowExtra?.(p.rule)}
      <Show when={open()}>
        <div id={panelId} class="flex flex-col gap-3 rounded-box bg-base-200/60 p-2.5">
          <Eyebrow
            label="Here"
            hint={RULE_FIELD_HINTS.overrides}
            right={
              <Show when={p.canEdit && mine() && !mine()!.official}>
                <Button size="xs" intent="quiet" icon={Trash} label={`Unbind ${p.rule.rule} here`} onClick={() => void unbindHere()}>Unbind here</Button>
              </Show>
            }
          />
          <RuleFields
            rule={p.rule}
            here={here()}
            names={{ rule: p.rule.rule, parent: p.parent, transport: transportOf(p.rule.boundVia) }}
            canEdit={p.canEdit}
            write={write}
          />
          <RuleBindings kind={p.kind} rule={ref()} label={label()} />
          <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
        </div>
      </Show>
    </li>
  );
}
