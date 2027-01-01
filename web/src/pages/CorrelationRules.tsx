import { For, Show, createContext, createEffect, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import ExpressionField from "../components/ExpressionField";
import Button from "../components/Button";
import CatalogKey from "../components/CatalogKey";
import { KeyRef } from "../components/CatalogRef";
import Switch from "../components/ui/Switch";
import Truncate from "../components/ui/Truncate";
import { identityColumn } from "../components/IdentityCell";
import CorrelationChangeDialog, { PreviewResult, type Applied } from "../components/CorrelationChange";
import { Copy, Pencil, Plus, Save, Trash } from "../components/icons";
import { createIdentity, entityLabel } from "../lib/entities";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { can, canFleet, useMe } from "../lib/auth";
import { describeError } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { eventRulesQuery } from "../lib/event_rules";
import { PILL_NEUTRAL } from "../lib/subscriptions";
import { whenGone } from "../lib/leave_guard";
import {
  EFFECTS,
  EFFECT_WORDS,
  PROTOCOLS,
  SIDES,
  TYPES,
  copyDraft,
  correlationDraftErrors,
  correlationDraftFrom,
  correlationRulesQuery,
  createCorrelationBody,
  createCorrelationRule,
  deleteCorrelationRule,
  emptyCorrelationDraft,
  eventChoices,
  eventWords,
  originalOf,
  previewCorrelationRule,
  previewNewBody,
  protocolWord,
  sideOf,
  typeOf,
  updateCorrelationBody,
  updateCorrelationRule,
  withinWords,
  type CorrelationChange,
  type CorrelationDraft,
  type CorrelationPreview,
  type CorrelationRule,
  type CorrelationType,
  type EventChoice,
} from "../lib/correlation_rules";
import { eventTypesQuery } from "../lib/event_types";

// Correlation rules (Catalog > Actions > Correlation rules, #3759): which alarm
// can cause which, and which events are only related. Each row has its switch. Every change, switching on or off,
// saving and deleting, is made from one dialog that previews it first (#4197).
// A shipped rule is read-only but for its switch, and Copy starts a rule of
// one's own from it. A rule rides rule:* like an event rule: any rule:read
// lists them, and every write takes a grant over the whole install. A preview
// lists alarms, so changing one needs alarm:read too.

export const CORRELATION_HINTS = {
  page:
    "A correlation rule says one event caused another, so the alarms group and whoever can open the cause is told once, or that two events are related, so each shows the other. An advanced feature for admins: one rule covers every alarm, there are no caps, and a wide one can hide a real fault.",
  event: "The alarm being explained. An event is named by the event rule that raises it; the rule matches on the value it reads. A Related to rule can name any event type.",
  cause: "The other event. For Caused by, the alarm that explains the first.",
  effect: "What the cause's alarm does to its component, as its severity level says.",
  side: "Where the cause sits from the event: upstream is something it depends on, downstream something that depends on it. Downstream explains a port's alarm by what is plugged into it, once that has a cause of its own.",
  joined: "What the connection between the two components carries. Any one of the ticked will do.",
  samePort: "The cause is about the very port the connection comes from.",
  within: "The longest time between the two events, from 1m to 168h.",
  when: "Narrows what the other fields picked: the rule fits only where this is true. It reads the values saved as each alarm opened.",
  type: "Caused by groups the alarm under its cause, and whoever can open the cause is told about the cause alone. Related to only shows the two on each other: nothing is grouped or held back.",
  enabled: "On or off. A change is for new alarms; you see what it would do first.",
  copyOf: "The shipped rule this one was copied from. Switching this on offers to switch that one off.",
} as const;

// Pending is a change waiting in the dialog.
type Pending = {
  rule: CorrelationRule;
  change: CorrelationChange & { delete?: boolean };
  title: string;
  confirmLabel: string;
  original?: CorrelationRule;
  done?: () => void;
};

type Ui = {
  choices: () => EventChoice[];
  canWrite: () => boolean;
  canDelete: () => boolean;
  canCreate: () => boolean;
  toggle: (r: CorrelationRule, on: boolean) => void;
  remove: (r: CorrelationRule) => void;
  edit: (r: CorrelationRule) => void;
  copy: (r: CorrelationRule) => void;
};
const UiContext = createContext<Ui | null>(null);

// EventCell is an event as a person knows it: the event rule's name, with the
// value it reads small under it.
function EventCell(p: { choices: EventChoice[]; event: CorrelationRule["event"] }): JSX.Element {
  const words = () => eventWords(p.choices, p.event);
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <Truncate class="text-[13px]" text={words().name} />
      {/* A value no event rule names shows once. */}
      <Show when={words().under}>
        <span class={["truncate text-[11px] text-faint", { "font-data": !p.event.event_type }]}>{words().under}</span>
      </Show>
    </span>
  );
}

function WhereCell(p: { rule: CorrelationRule }): JSX.Element {
  const protocols = () => (p.rule.relationship.protocols ?? []).map(protocolWord).join(", ");
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <span class="truncate text-[13px]">{sideOf(p.rule.relationship.side).label}</span>
      <Show when={protocols()}>
        <Truncate class="text-[11px] text-faint" text={p.rule.relationship.same_port ? `${protocols()}, same port` : protocols()} />
      </Show>
    </span>
  );
}

// RuleSwitch is a rule's on or off. Turning it does not change it: it opens the
// preview, and the switch moves when the change is made. A person who may not
// change it reads the state.
function RuleSwitch(p: { rule: CorrelationRule; hideLabel?: boolean }): JSX.Element {
  const ui = useContext(UiContext)!;
  return (
    <Show
      when={ui.canWrite()}
      fallback={p.rule.enabled ? <span class="badge badge-soft badge-success badge-sm">on</span> : <span class={PILL_NEUTRAL}>off</span>}
    >
      {/* The click stays here: the row under it opens the rule. */}
      <span class="inline-flex" onClick={(e) => e.stopPropagation()}>
        <Switch checked={p.rule.enabled} onChange={(on) => ui.toggle(p.rule, on)} label={`${entityLabel(p.rule)} on`} hideLabel={p.hideLabel ?? true} />
      </span>
    </Show>
  );
}

export default function CorrelationRules(): JSX.Element {
  const me = useMe();
  const rules = useRead(correlationRulesQuery);
  const eventRules = useRead(eventRulesQuery);
  const choices = createMemo(() => eventChoices(eventRules.data ?? []));
  const rows = () => (rules.data ?? []).slice().sort((a, b) => a.name.localeCompare(b.name));
  const reads = () => can(me.data, "alarm", "read");
  const canCreate = () => canFleet(me.data, "rule", "create");
  const canWrite = () => canFleet(me.data, "rule", "update") && reads();
  const canDelete = () => canFleet(me.data, "rule", "delete") && reads();
  const blades = createBladeController();
  const [editing, setEditing] = createSignal<string | null>(null);
  const [copying, setCopying] = createSignal<CorrelationRule | null>(null);
  const [pending, setPending] = createSignal<Pending | null>(null);
  const editRow = () => rules.data?.find((r) => r.id === editing());
  const show = (r: CorrelationRule) => blades.push({ kind: "correlation_rule", id: catalogAddress(r) });

  const ui: Ui = {
    choices,
    canWrite,
    canDelete,
    canCreate,
    toggle: (r, on) =>
      setPending({
        rule: r,
        change: { enabled: on },
        title: on ? `Turn on ${entityLabel(r)}` : `Turn off ${entityLabel(r)}`,
        confirmLabel: on ? "Turn on" : "Turn off",
        original: on ? originalOf(r, rules.data ?? []) : undefined,
      }),
    remove: (r) =>
      setPending({ rule: r, change: { delete: true }, title: `Delete ${entityLabel(r)}`, confirmLabel: "Delete rule", done: () => blades.close() }),
    edit: (r) => {
      blades.close();
      setEditing(r.id);
    },
    copy: (r) => {
      blades.close();
      setCopying(() => r);
    },
  };

  async function apply(p: Pending, how: Applied) {
    if (p.change.delete) {
      await deleteCorrelationRule(p.rule, how.include);
    } else {
      await updateCorrelationRule(p.rule, { ...p.change, ...(how.turnOffOriginal ? { turn_off_original: true } : {}), ...how.include });
    }
    setPending(null);
    p.done?.();
    await revalidated(correlationRulesQuery.key);
  }

  const columns: FlatColumn<CorrelationRule>[] = [
    identityColumn<CorrelationRule>(),
    { key: "event", label: "Event", width: "128px", sortVal: (r) => eventWords(choices(), r.event).name, cell: (r) => <EventCell choices={choices()} event={r.event} /> },
    { key: "type", label: "Type", width: "94px", sortVal: (r) => r.type, cell: (r) => <span class="whitespace-nowrap text-[13px]">{typeOf(r.type).label}</span> },
    { key: "other", label: "Other event", width: "128px", sortVal: (r) => eventWords(choices(), r.related_event).name, cell: (r) => <EventCell choices={choices()} event={r.related_event} /> },
    { key: "where", label: "Where", width: "104px", sortVal: (r) => r.relationship.side, cell: (r) => <WhereCell rule={r} /> },
    { key: "official", label: "Origin", width: "74px", sortVal: (r) => String(r.official), cell: (r) => (r.official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>) },
    { key: "enabled", label: "On", width: "58px", sortVal: (r) => String(r.enabled), cell: (r) => <RuleSwitch rule={r} /> },
  ];

  return (
    <UiContext value={ui}>
      <div class="flex min-h-full flex-col gap-4">
        <FlatList<CorrelationRule>
          config={{
            entity: { name: "correlation rule", plural: "correlation rules" },
            fixedLayout: true,
            rows,
            loading: () => rules.isPending,
            error: () => rules.error,
            filterKeys: [
              { key: "name", type: "string", hint: "substring", get: (r) => `${entityLabel(r)} ${catalogAddress(r)}`, values: () => [] },
              { key: "reads", type: "string", hint: "exact", get: (r) => [r.event, r.related_event].map((e) => e.sample_key || e.event_type || "").join(" "), values: () => [...new Set(rows().flatMap((r) => [r.event, r.related_event].map((e) => e.sample_key || e.event_type || "")))] },
              { key: "type", type: "string", hint: "exact", get: (r) => r.type, values: () => TYPES.map((t) => t.type) },
              { key: "enabled", type: "string", hint: "exact", get: (r) => (r.enabled ? "on" : "off"), values: () => ["on", "off"] },
              { key: "official", type: "string", hint: "exact", get: (r) => (r.official ? "official" : "custom"), values: () => ["official", "custom"] },
            ],
            filterPlaceholder: "filter by name, value…",
            columns,
            empty: "No correlation rules. A correlation rule groups an alarm under its cause, or shows two events as related.",
            rowId: (r) => catalogAddress(r),
            rowFind: findCatalogRow,
            blades: { registry: { correlation_rule: ruleBlade }, rootKind: "correlation_rule", controller: blades },
            railExtra: () => <InfoTip label="correlation rules" text={CORRELATION_HINTS.page} />,
            create: canCreate()
              ? {
                  label: "New correlation rule",
                  can: canCreate,
                  body: (ctx) => <CorrelationForm choices={choices} names={() => (rules.data ?? []).map((r) => r.name)} onSaved={ctx.select} />,
                }
              : undefined,
          }}
        />
      </div>

      <Show when={editing() ? editRow() : undefined}>
        {(r) => {
          const gone = whenGone();
          const back = () => {
            setEditing(null);
            show(r());
          };
          return (
            <Drawer open={true} onClose={back} title={<span>Edit {entityLabel(r())}</span>}>
              <CorrelationForm
                rule={r()}
                choices={choices}
                names={() => []}
                // Saving a change goes through the preview, as every change does.
                onChange={(change, rule) =>
                  setPending({
                    rule,
                    change,
                    title: `Change ${entityLabel(rule)}`,
                    confirmLabel: "Apply change",
                    original: change.enabled === true ? originalOf(rule, rules.data ?? []) : undefined,
                    done: () => {
                      if (!gone()) back();
                    },
                  })
                }
                onSaved={() => back()}
              />
            </Drawer>
          );
        }}
      </Show>

      <Show when={copying()} keyed>
        {(from) => (
          <Drawer open={true} onClose={() => setCopying(null)} title={`Copy ${entityLabel(from)}`}>
            <CorrelationForm
              start={copyDraft(from, (rules.data ?? []).map((r) => r.name))}
              choices={choices}
              names={() => (rules.data ?? []).map((r) => r.name)}
              onSaved={async (made) => {
                await revalidated(correlationRulesQuery.key);
                setCopying(null);
                show(made);
              }}
            />
          </Drawer>
        )}
      </Show>

      <Show when={pending()} keyed>
        {(p) => (
          <CorrelationChangeDialog
            rule={p.rule}
            change={p.change}
            title={p.title}
            confirmLabel={p.confirmLabel}
            original={p.original}
            onApply={(how) => apply(p, how)}
            onClose={() => setPending(null)}
          />
        )}
      </Show>
    </UiContext>
  );
}

// ---- the blade ---------------------------------------------------------------

function useRule(address: string) {
  const rules = useRead(correlationRulesQuery);
  return { row: () => findCatalogRow(rules.data, address), loaded: () => rules.isSuccess };
}

function RuleBladeTitle(p: { name: string }): JSX.Element {
  const row = useRule(p.name).row;
  return <BladeTitle row={row} fallback={p.name} />;
}

export const ruleBlade: BladeDef = {
  Title: (p) => <RuleBladeTitle name={p.id} />,
  Body: (p) => <RuleBladeBody name={p.id} />,
};

function RuleBladeBody(p: { name: string }): JSX.Element {
  const edit = useBladeEdit();
  const blades = useBlades();
  const ui = useContext(UiContext)!;
  const lookup = useRule(p.name);
  const row = lookup.row;

  edit.bind({
    primary: () => {
      const r = row();
      if (!r) return undefined;
      if (r.official) return ui.canCreate() ? { label: "Copy", icon: <Copy size={15} />, onClick: () => ui.copy(r) } : undefined;
      return ui.canWrite() ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.edit(r) } : undefined;
    },
    destructive: () => {
      const r = row();
      if (!r || r.official || !ui.canDelete()) return undefined;
      return { label: "Delete", icon: <Trash size={15} />, tone: "danger", onClick: () => ui.remove(r) };
    },
  });

  // A rule deleted while its blade is open closes the blade.
  createEffect(
    () => lookup.loaded() && !row(),
    (gone) => {
      if (gone) blades.close();
    },
    { defer: true },
  );

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">{lookup.loaded() ? "Correlation rule not found." : "Loading…"}</p>}>
      {(r) => (
        <div class="flex flex-col gap-5">
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={r().namespace} name={r().name} />} />
            <KVStacked label="On" hint={CORRELATION_HINTS.enabled} value={<RuleSwitch rule={r()} />} />
            <KVStacked label="Origin" value={r().official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>} />
            <KVStacked label="Type" hint={CORRELATION_HINTS.type} value={typeOf(r().type).label} />
            <Show when={r().copy_of}>
              {(name) => <div class="col-span-2"><KVStacked label="Copy of" hint={CORRELATION_HINTS.copyOf} value={<span class="font-data">{name()}</span>} /></div>}
            </Show>
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked label="Event" hint={CORRELATION_HINTS.event} value={<BladeEvent choices={ui.choices()} event={r().event} />} />
            <KVStacked label={typeOf(r().type).label} hint={CORRELATION_HINTS.cause} value={<BladeEvent choices={ui.choices()} event={r().related_event} />} />
            <KVStacked label="Where" hint={CORRELATION_HINTS.side} value={`${sideOf(r().relationship.side).label}: ${sideOf(r().relationship.side).means}`} />
            <Show when={r().relationship.protocols?.length}>
              <KVStacked label="Joined by" hint={CORRELATION_HINTS.joined} value={(r().relationship.protocols ?? []).map(protocolWord).join(", ")} />
            </Show>
            <Show when={r().related_event.alarm_effect}>
              {(e) => <KVStacked label={r().type === "related_to" ? "Other alarm's effect" : "Cause's effect"} hint={CORRELATION_HINTS.effect} value={EFFECT_WORDS[e()] || e()} />}
            </Show>
            <Show when={r().relationship.same_port}>
              <KVStacked label="Port" hint={CORRELATION_HINTS.samePort} value="the same port" />
            </Show>
            <KVStacked label="Within" hint={CORRELATION_HINTS.within} value={<span class="font-data">{withinWords(r().time_limit)}</span>} />
          </div>
          <Show when={r().when}>
            <section class="flex flex-col gap-2" aria-label="When">
              <Eyebrow label="When" hint={CORRELATION_HINTS.when} />
              <code class="break-all font-data text-[12px] text-base-content/80" data-testid="correlation-when">{r().when}</code>
            </section>
          </Show>
        </div>
      )}
    </Show>
  );
}

function BladeEvent(p: { choices: EventChoice[]; event: CorrelationRule["event"] }): JSX.Element {
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <span class="break-words">{eventWords(p.choices, p.event).name}</span>
      <span class="text-[11px] text-faint">
        <Show when={p.event.sample_key} fallback="event type">{(key) => <KeyRef name={key()} />}</Show>
      </span>
    </span>
  );
}

// ---- the form ----------------------------------------------------------------

// CorrelationForm writes a rule: a new one, a copy (start), or a change to a
// saved one (rule). A new rule is saved switched off, and can be previewed
// first. A change is handed to onChange, which previews it before it is made.
export function CorrelationForm(p: {
  rule?: CorrelationRule;
  start?: CorrelationDraft;
  choices: () => EventChoice[];
  names: () => string[];
  onChange?: (change: CorrelationChange, rule: CorrelationRule) => void;
  onSaved: (r: CorrelationRule) => void;
}): JSX.Element {
  const opened = p.rule;
  const editing = !!opened;
  const start = opened ? correlationDraftFrom(opened) : (p.start ?? emptyCorrelationDraft());
  const ident = createIdentity({ display: start.label, name: start.name || undefined });
  const [description, setDescription] = createSignal(start.description);
  const [type, setType] = createSignal(start.type);
  const [eventKey, setEventKey] = createSignal(start.eventKey);
  const [eventType, setEventType] = createSignal(start.eventType);
  const [relatedKey, setRelatedKey] = createSignal(start.relatedKey);
  const [relatedType, setRelatedType] = createSignal(start.relatedType);
  const eventTypes = useRead(eventTypesQuery, () => type() === "related_to" && ([] as const), { retry: false });
  const [effect, setEffect] = createSignal(start.effect);
  const [side, setSide] = createSignal(start.side);
  const [protocols, setProtocols] = createSignal(start.protocols);
  const [samePort, setSamePort] = createSignal(start.samePort);
  const [timeLimit, setTimeLimit] = createSignal(start.timeLimit);
  const [when, setWhen] = createSignal(start.when);
  const [whenOk, setWhenOk] = createSignal<boolean | undefined>(undefined);
  const [touched, setTouched] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);
  const [preview, setPreview] = createSignal<CorrelationPreview | null>(null);
  const [previewing, setPreviewing] = createSignal(false);

  const draft = (): CorrelationDraft => ({
    name: ident.name(), label: ident.display(), description: description(), type: type(), eventKey: eventKey(), eventType: eventType(), relatedKey: relatedKey(), relatedType: relatedType(), effect: effect(),
    side: side(), protocols: protocols(), samePort: samePort(), timeLimit: timeLimit(), when: when(), copyOf: start.copyOf,
  });
  const errors = createMemo(() => {
    const e = correlationDraftErrors(draft(), editing);
    if (!editing && !e.name && p.names().includes(ident.name().trim())) e.name = "A rule already has this name.";
    return e;
  });
  const whenReady = () => !when().trim() || whenOk() === true;
  const valid = () => Object.keys(errors()).length === 0 && whenReady();
  const shown = (k: keyof ReturnType<typeof errors>) => (
    <Show when={touched() && errors()[k]}>{(m) => <span class="text-[11px] text-error">{m()}</span>}</Show>
  );

  // A preview answers for the draft it was asked about, and goes as that changes.
  createEffect(
    () => JSON.stringify(previewNewBody(draft())),
    () => {
      setPreview(null);
    },
  );

  useFormActions().bind({
    submitLabel: editing ? "Preview and save" : "Create rule",
    submitIcon: editing ? Save : Plus,
    submit: () => void submit(),
    busy,
  });

  async function ask() {
    setTouched(true);
    if (!valid()) return;
    setPreviewing(true);
    setFormErr(null);
    const asked = JSON.stringify(previewNewBody(draft()));
    try {
      const answer = await previewCorrelationRule(previewNewBody(draft()));
      if (asked === JSON.stringify(previewNewBody(draft()))) setPreview(() => answer);
    } catch (e) {
      setFormErr(describeError(e));
    }
    setPreviewing(false);
  }

  async function submit() {
    setTouched(true);
    if (!valid()) return;
    setFormErr(null);
    if (opened) {
      const change = updateCorrelationBody(draft(), opened);
      if (Object.keys(change).length === 0) p.onSaved(opened);
      else p.onChange?.(change, opened);
      return;
    }
    setBusy(true);
    try {
      const made = await createCorrelationRule(createCorrelationBody(draft()));
      await revalidated(correlationRulesQuery.key);
      p.onSaved(made);
    } catch (e) {
      setFormErr(describeError(e));
    }
    setBusy(false);
  }

  const toggle = (name: string, on: boolean) => setProtocols((cur) => (on ? [...cur, name] : cur.filter((x) => x !== name)));
  // A value the draft holds that no event rule reads is still offered, as itself.
  const options = (chosen: string) =>
    chosen && !p.choices().some((c) => c.key === chosen) ? [...p.choices(), { key: chosen, name: chosen }] : p.choices();

  // A type changes what each side may say. Related to starts on the same system
  // and on any effect, as the API does; Caused by takes neither same system nor
  // an event type.
  function retype(next: CorrelationType) {
    setType(next);
    if (next === "related_to") {
      setSide("same_system");
      setEffect("");
      return;
    }
    if (side() === "same_system") setSide("upstream");
    setEventType("");
    setRelatedType("");
    setEffect("outage");
  }

  // One side's select: an event rule's alarm by the value it reads, or, for a
  // Related to rule, an event type, which the option's value marks.
  const TYPED = "type:";
  const typeNames = (chosen: string) => {
    const names = (eventTypes.data ?? []).map((t) => t.name);
    return chosen && !names.includes(chosen) ? [...names, chosen] : names;
  };
  const eventSelect = (label: () => string, hint: string, key: () => string, typed: () => string, set: (key: string, type: string) => void, err: "eventKey" | "relatedKey") => {
    const value = () => (typed() ? TYPED + typed() : key());
    const pick = (v: string) => (v.startsWith(TYPED) ? set("", v.slice(TYPED.length)) : set(v, ""));
    const alarms = () => <For each={options(key())} keyed={(c) => c.key}>{(c) => <option value={c().key}>{c().name}</option>}</For>;
    return (
      <div class="flex min-w-0 flex-col gap-1">
        <FieldRow label={label()} info={hint}>
          <select ref={bindSelectValue(value, () => [type(), options(key()), typeNames(typed())])} class="select select-bordered w-full" onChange={(e) => pick(e.currentTarget.value)}>
            <option value="">Pick an event</option>
            <Show when={type() === "related_to"} fallback={alarms()}>
              <optgroup label="Alarms">{alarms()}</optgroup>
              <optgroup label="Event types">
                <For each={typeNames(typed())}>{(t) => <option value={TYPED + t}>{t}</option>}</For>
              </optgroup>
            </Show>
          </select>
        </FieldRow>
        <Show when={key()}><span class="font-data text-[11px] text-faint">{key()}</span></Show>
        <Show when={typed()}><span class="text-[11px] text-faint">event type</span></Show>
        {shown(err)}
      </div>
    );
  };

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="correlation-form-error"><span>{formErr()}</span></div>
      </Show>
      <div class="grid gap-3 sm:grid-cols-2">
        <FieldRow bind="label" info="A friendly name for this rule; optional.">
          <input class="input input-bordered w-full" value={ident.display()} onInput={(e) => ident.setDisplay(e.currentTarget.value)} />
        </FieldRow>
        <Show when={!editing} fallback={<KVStacked bind="name" mono value={opened!.name} hint="How the API and CLI address this rule; it cannot be changed." />}>
          <div class="flex flex-col gap-1">
            <FieldRow bind="name" info="How the API and CLI address this rule: lowercase letters, digits and hyphens.">
              <input class="input input-bordered w-full font-data" value={ident.name()} onInput={(e) => ident.setName(e.currentTarget.value)} aria-required="true" />
            </FieldRow>
            {shown("name")}
          </div>
        </Show>
      </div>
      <FieldRow label="Description">
        <input class="input input-bordered w-full" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
      </FieldRow>

      <fieldset class="flex flex-col gap-1.5">
        <legend class="mb-1.5"><Eyebrow label="Type" hint={CORRELATION_HINTS.type} /></legend>
        <For each={TYPES}>
          {(t) => (
            <label class="flex items-start gap-2 text-sm">
              <input type="radio" class="radio radio-sm mt-0.5" name="correlation-type" checked={type() === t.type} onChange={() => retype(t.type)} />
              <span><span class="font-medium">{t.label}</span>: <span class="text-muted">{t.means}</span></span>
            </label>
          )}
        </For>
      </fieldset>

      <div class="grid gap-3 sm:grid-cols-2">
        {eventSelect(() => "Event", CORRELATION_HINTS.event, eventKey, eventType, (k, t) => { setEventKey(k); setEventType(t); }, "eventKey")}
        {eventSelect(() => typeOf(type()).label, CORRELATION_HINTS.cause, relatedKey, relatedType, (k, t) => { setRelatedKey(k); setRelatedType(t); }, "relatedKey")}
      </div>

      <fieldset class="flex flex-col gap-1.5">
        <legend class="mb-1.5"><Eyebrow label="Where" hint={CORRELATION_HINTS.side} /></legend>
        <For each={SIDES.filter((s) => type() === "related_to" || s.side !== "same_system")}>
          {(s) => (
            <label class="flex items-start gap-2 text-sm">
              <input type="radio" class="radio radio-sm mt-0.5" name="correlation-side" checked={side() === s.side} onChange={() => setSide(s.side)} />
              <span><span class="font-medium">{s.label}</span>: <span class="text-muted">{s.means}</span></span>
            </label>
          )}
        </For>
      </fieldset>

      <Show when={side() !== "same_system"}>
      <fieldset class="flex flex-col gap-1.5">
        <legend class="mb-1.5"><Eyebrow label="Joined by" hint={CORRELATION_HINTS.joined} /></legend>
        <div class="flex flex-wrap gap-x-4 gap-y-2">
          <For each={PROTOCOLS}>
            {(x) => (
              <label class="flex items-center gap-2 text-sm">
                <input type="checkbox" class="checkbox checkbox-sm" checked={protocols().includes(x.name)} onChange={(e) => toggle(x.name, e.currentTarget.checked)} />
                <span>{x.label}</span>
              </label>
            )}
          </For>
        </div>
        {shown("protocols")}
        <Show when={side() === "upstream" || type() === "related_to"}>
          <label class="flex items-center gap-2 text-sm">
            <input type="checkbox" class="checkbox checkbox-sm" checked={samePort()} onChange={(e) => setSamePort(e.currentTarget.checked)} />
            <span>Same port</span>
            <InfoTip label="same port" text={CORRELATION_HINTS.samePort} />
          </label>
        </Show>
      </fieldset>
      </Show>

      <div class="grid gap-3 sm:grid-cols-2">
        {/* An effect is an alarm's, so an event type has none. */}
        <Show when={!relatedType()}>
        <FieldRow label={type() === "related_to" ? "Other alarm's effect" : "Cause's effect"} info={CORRELATION_HINTS.effect}>
          <select ref={bindSelectValue(effect, () => EFFECTS)} class="select select-bordered w-full" onChange={(e) => setEffect(e.currentTarget.value)}>
            <For each={EFFECTS}>{(x) => <option value={x.value}>{x.label}</option>}</For>
          </select>
        </FieldRow>
        </Show>
        <div class="flex flex-col gap-1">
          <FieldRow label="Within" info={CORRELATION_HINTS.within}>
            <input class="input input-bordered w-full font-data" value={timeLimit()} onInput={(e) => setTimeLimit(e.currentTarget.value)} />
          </FieldRow>
          {shown("timeLimit")}
        </div>
      </div>

      <FieldRow label="When" info={CORRELATION_HINTS.when}>
        <ExpressionField site="correlation" keyless sampleKey="" label="When" placeholder={'event.value["battery-charge"] < 0.1'} value={when()} onInput={setWhen} onCheck={setWhenOk} />
      </FieldRow>

      {/* A new Related to rule has no preview: its links are not previewed (#4579). */}
      <Show when={!editing && type() === "caused_by"}>
        <div class="flex flex-col gap-3">
          <div><Button reads intent="quiet" loading={previewing()} onClick={() => void ask()}>Preview</Button></div>
          <Show when={preview()}>{(x) => <PreviewResult preview={x()} />}</Show>
        </div>
      </Show>
    </form>
  );
}
