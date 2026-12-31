import RuleSeverity from "./RuleSeverity";
import { For, Show, createMemo, createSignal, createUniqueId, mapArray, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import EntityLink from "./EntityLink";
import RuleFields, { RULE_FIELD_HINTS } from "./RuleFields";
import RuleBindings, { invalidateRuleReads } from "./RuleBindings";
import Picker from "./ui/Picker";
import Tooltip from "./ui/Tooltip";
import { ChevronDown, Plus, RefreshCw, Trash, X } from "./icons";
import { describeError } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { confirmAction } from "../lib/confirm";
import { useRead } from "../lib/read";
import { useSeverity } from "../lib/severity";
import {
  ENTITIES,
  KINDS,
  an,
  bindBody,
  bindRule,
  effectiveQuery,
  overriddenHere,
  patchBinding,
  rowKey,
  ruleCatalogQuery,
  transportOf,
  unbindRule,
  viaWords,
  type EffectiveRule,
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
// (lib/rule_bindings ENTITIES), each a group configured by KINDS. Where the
// group's read says the caller may bind (its actions, the writes' own checks;
// no host decides) an author binds a catalog rule here, overrides a field here or unbinds here; a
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
  "system-event": "The event rules evaluated on the system: each reads the system's members and slots together and, with a severity, raises the system's alarm.",
  "system-calc": "The calc rules computed on the system: each folds its members' values into one of its own.",
};

const HEALTH_RULES_HINT =
  "The rules that decide the health of every system built to this standard. While a rule holds on a system it opens an alarm there, and the alarm's severity says what that does to the system's health (a Warning does nothing to it). Three ship with Omniglass and are bound to every system: open one to change or turn it off for this standard. The one that raises a Warning, system-incomplete, is listed with the other rules.";

// A bind's target on this entity: its uuid, which every bind route reads.
const targetOf = (e: EntityRef) => e.id;

export default function EffectiveRules(
  p: {
    entity: EntityRef;
    // The product or standard a component or system is bound through, by label.
    parent?: string;
    kinds?: RuleKind[];
    testid?: string;
    // Lists the system event rules whose alarm moves health first, as the
    // health rules (#3645), and the rest after them.
    healthRules?: boolean;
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
  p: { kind: RuleKind; entity: EntityRef; parent?: string; healthRules?: boolean } & EffectiveRulesSlots,
): JSX.Element {
  // Overridden inline: a focus refetch would rebuild a row under an edit.
  const q = useRead(effectiveQuery, () => [p.kind, p.entity.kind, p.entity.id, p.entity.namespace] as const, { refetchOnFocus: false });
  const catalog = useRead(ruleCatalogQuery, () => [p.kind] as const);
  // An event or calc rule's effective read carries no label: the catalog's does.
  const labelOf = (r: EffectiveRule) => {
    const c = catalog.data?.find((x) => x.namespace === r.namespace && x.name === r.rule);
    const own = r.label;
    return entityLabel({ name: r.rule, label: own ? own : c?.label });
  };
  const rows = createMemo(() => q.data?.rules ?? []);
  // The server says whether the caller may bind, override and unbind here
  // (the read's actions, the writes' own checks); the group never works it out.
  const canEdit = () => !!q.data?.actions.includes("bind");
  // The rows as the lists that show them: one, or with healthRules the rules
  // whose severity moves health and then the others, each only when it has any.
  const scale = useSeverity();
  const split = () => !!p.healthRules && p.kind === "system-event";
  const movesHealth = (r: EffectiveRule) => !!r.severity && scale().effect(r.severity) !== "none";
  const title = () => (split() ? "Health rules" : KINDS[p.kind].title);
  const lists = createMemo(() => {
    const keys = (rs: EffectiveRule[]) => rs.map(rowKey);
    if (!split()) return [{ label: title(), keys: keys(rows()) }];
    return [
      { label: title(), keys: keys(rows().filter(movesHealth)) },
      { label: "Other event rules", keys: keys(rows().filter((r) => !movesHealth(r))) },
    ];
  });
  // How a rule reaches here, when every row reaches the same way, is said once
  // under the list rather than on each row.
  const sharedVia = createMemo(() => {
    const ws = rows().map((r) => viaWords(r.boundVia, p.entity.kind));
    return ws.length > 1 && ws.every((w) => w === ws[0]) ? ws[0] : "";
  });
  const byKey = createMemo(() => new Map(rows().map((r) => [rowKey(r), r])));
  const named = createMemo(() => new Set(rows().map((r) => `${r.namespace}/${r.rule}`)));

  const [adding, setAdding] = createSignal(false);
  const [pick, setPick] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const options = createMemo(() =>
    (catalog.data ?? [])
      .filter((c) => !named().has(`${c.namespace}/${c.name}`))
      .map((c) => ({ value: `${c.namespace}/${c.name}`, label: entityLabel(c), detail: `${c.namespace}/${c.name}${c.enabled ? "" : ", disabled"}` })),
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
      await invalidateRuleReads();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  // Each rule's row is built once here, not in the list that shows it: a
  // severity changed moves a rule between the two lists, and its row moves
  // with it, open and with what was typed in it (#4441).
  const built = createMemo(mapArray(
    () => rows().map(rowKey),
    (k) => [k, (
      <Show when={byKey().get(k)}>
        {(r) => <RuleRow rule={r()} label={labelOf(r())} canEdit={canEdit()} viaShared={!!sharedVia()} {...p} />}
      </Show>
    )] as const,
  ));
  const rowsByKey = createMemo(() => new Map(built()));

  // A kind with no rule here is drawn only for someone who can add one.
  const none = () => q.isSuccess && rows().length === 0 && !canEdit() && !p.footer;
  return (
    <Show when={!none()}>
    <section class="flex flex-col gap-2" aria-label={`${KINDS[p.kind].title} here`} data-testid={`effective-${p.kind}`}>
      <Eyebrow
        label={`${title()}${q.data ? ` (${lists()[0].keys.length})` : ""}`}
        hint={split() ? HEALTH_RULES_HINT : GROUP_HINTS[p.kind]}
        right={
          <Show when={canEdit() && !adding() && rows().length > 0}>
            <Button size="xs" intent="quiet" icon={Plus} label={`Bind a rule: ${KINDS[p.kind].noun} here`} onClick={() => { setAdding(true); setErr(null); }}>Bind a rule</Button>
          </Show>
        }
      />
      <Show when={q.isPending}>
        <div class="h-9 rounded-box border border-base-300 px-3 py-2 text-[12px] text-faint">Loading…</div>
      </Show>
      <Show when={q.error}>
        <div role="alert" class="alert alert-error alert-soft flex items-center py-1.5 text-xs">
          <span>The {KINDS[p.kind].noun}s here did not load: {describeError(q.error)}</span>
          <Button reads size="xs" intent="quiet" icon={RefreshCw} class="ml-auto" onClick={() => void q.refetch()}>Retry</Button>
        </div>
      </Show>
      <Show when={q.isSuccess && rows().length === 0}>
        <div class="flex flex-wrap items-center gap-2 rounded-box border border-dashed border-base-300 px-3 py-2 text-[12px]" data-testid={`effective-${p.kind}-empty`}>
          <span class="text-muted">{ENTITIES[p.entity.kind].empty(KINDS[p.kind].noun)}</span>
          <Show when={canEdit() && !adding()}>
            <Button size="xs" intent="quiet" icon={Plus} label={`Bind a rule: ${KINDS[p.kind].noun} here`} class="ml-auto" onClick={() => { setAdding(true); setErr(null); }}>Bind a rule</Button>
          </Show>
        </div>
      </Show>
      <Show when={rows().length > 0}>
        <For each={lists()} keyed={(l) => l.label}>
          {(l, i) => (
            <Show when={l().keys.length > 0}>
              <Show when={i() > 0}><span class="eyebrow pt-1">{l().label} ({l().keys.length})</span></Show>
              <ul aria-label={l().label} class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300">
                <For each={l().keys}>{(k) => <>{rowsByKey().get(k)}</>}</For>
              </ul>
            </Show>
          )}
        </For>
        <Show when={sharedVia()}>
          {(w) => <span data-testid="rule-via-shared" class="text-[11px] text-faint">Each {w()}.</span>}
        </Show>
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
            <Button reads size="xs" icon={X} onClick={() => { setAdding(false); setErr(null); }}>Cancel</Button>
            <Button size="xs" intent="action" icon={Plus} loading={busy()} onClick={() => void bind()}>Bind here</Button>
          </div>
        </div>
      </Show>
      <Show when={err()}>{(m) => <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs"><span>{m()}</span></div>}</Show>
      {p.footer?.(p.kind)}
    </section>
    </Show>
  );
}

function RuleRow(
  p: { kind: RuleKind; rule: EffectiveRule; label?: string; entity: EntityRef; parent?: string; canEdit: boolean; viaShared?: boolean } & EffectiveRulesSlots,
): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const panelId = createUniqueId();
  const ref = () => ({ namespace: p.rule.namespace, name: p.rule.rule });
  const here = () => p.entity.kind;
  const subjectParts = () => (p.rule.subject ? p.rule.subject.split(", ") : ["its slots"]);
  // The binding at this entity's point is the read's own here_binding_id:
  // the editor writes to it (or makes it), and Unbind here removes it. Never
  // a point name, which another placement may share.
  const mine = () => p.rule.hereId;
  const boundHere = () => p.rule.boundVia.includes(here());
  // Turned off by this entity's own binding: said in words, so the count of
  // overrides is of the others.
  const offHere = () => !p.rule.enabled && p.rule.from.enabled?.from === here();
  const overridden = () => overriddenHere(p.rule.from, here()) - (offHere() ? 1 : 0);
  const label = () => (p.label ? p.label : entityLabel({ name: p.rule.rule, label: p.rule.label }));

  // A write names the rule by uuid where the read has one: the list may be
  // older than a rename (#4441).
  const writeRef = () => ({ namespace: p.rule.namespace, name: p.rule.ruleId ?? p.rule.rule });
  async function write(body: Record<string, unknown>) {
    const at = mine();
    if (at) await patchBinding(p.kind, writeRef(), at, body);
    else await bindRule(p.kind, writeRef(), bindBody(here(), targetOf(p.entity), body));
    await invalidateRuleReads();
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
      await unbindRule(p.kind, writeRef(), at);
      await invalidateRuleReads();
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // A kind with a catalog page links its rule there (KINDS.page).
  const ruleLink = () => {
    const page = KINDS[p.kind].page;
    if (!page) return <span class="break-words">{label()}</span>;
    return <EntityLink kind={page} entity={{ name: `${p.rule.namespace}/${p.rule.rule}`, label: label() }} />;
  };

  return (
    <li class="flex flex-col gap-1.5 px-3 py-2" data-testid={`effective-rule-${p.rule.rule}`}>
      <div class="flex flex-wrap items-center gap-2">
        <span class="flex min-w-32 flex-1 flex-col">
          <span class="text-sm">{ruleLink()}</span>
          <span class="flex min-w-0 flex-wrap items-baseline gap-x-2 text-[11px] text-faint">
            <span class="truncate font-data">{p.rule.rule}</span>
            {/* Each key it reads is kept whole, so a long list wraps between keys. */}
            <Show when={p.rule.subject || !p.rule.description}><span class="inline-flex min-w-0 flex-wrap items-baseline gap-x-1">
              {KINDS[p.kind].subjectVerb}
              <For each={subjectParts()}>
                {(k, i) => <span data-testid="rule-read" class="whitespace-nowrap font-data text-muted">{k}{i() < subjectParts().length - 1 ? "," : ""}</span>}
              </For>
            </span></Show>
            <Show when={!p.viaShared}>
              <span data-testid="rule-via">{viaWords(p.rule.boundVia, here())}</span>
            </Show>
          </span>
        </span>
        {/* One group, so on a phone it wraps below the name whole. */}
        <span class="ml-auto flex flex-wrap items-center justify-end gap-2">
          <Show when={KINDS[p.kind].fields.some((f) => f.control === "severity")}>
            <RuleSeverity severity={p.rule.severity} />
          </Show>
          {/* Enabled is the quiet state and takes no space: only disabled says so. */}
          <Show when={!p.rule.enabled}>
            <span class="badge badge-sm badge-ghost shrink-0">{offHere() ? "disabled here" : "disabled"}</span>
          </Show>
          <Show when={overridden() > 0}>
            <Tooltip as="span" tabIndex={0} class="badge badge-sm badge-soft badge-info shrink-0" content="Fields set by this entity's own binding, not inherited">
              {overridden()} overridden here
            </Tooltip>
          </Show>
          {p.rowActions?.(p.rule)}
          <Button reads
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
        </span>
      </div>
      {/* At the row's full width, so it never shares a narrow drawer with the badges. */}
      <Show when={p.rule.description}>{(d) => <p class="text-xs text-base-content/75">{d()}</p>}</Show>
      <Show when={p.rule.problem}>
        {(m) => <div role="alert" class="alert alert-warning alert-soft py-1 text-xs"><span>Does not compile here, so it evaluates nothing: {m()}</span></div>}
      </Show>
      {/* Built once for the row: a form opened here holds what was typed, and
          every read of the rules hands back a new row object (#4239). */}
      {untrack(() => p.rowExtra?.(p.rule))}
      <Show when={open()}>
        <div id={panelId} class="flex flex-col gap-3 rounded-box bg-base-200/60 p-2.5">
          <Eyebrow
            label="Here"
            hint={RULE_FIELD_HINTS.overrides}
            right={
              <Show when={p.canEdit && mine() && !p.rule.hereOfficial}>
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
