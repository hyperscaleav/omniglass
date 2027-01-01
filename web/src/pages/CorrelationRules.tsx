import { Show, createContext, createEffect, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import CatalogKey from "../components/CatalogKey";
import { KeyRef } from "../components/CatalogRef";
import Switch from "../components/ui/Switch";
import Truncate from "../components/ui/Truncate";
import { identityColumn } from "../components/IdentityCell";
import CorrelationChangeDialog, { type Applied } from "../components/CorrelationChange";
import CorrelationForm, { CORRELATION_HINTS } from "../components/CorrelationForm";
import { Copy, Pencil, Trash } from "../components/icons";
import { entityLabel } from "../lib/entities";
import { can, canFleet, useMe } from "../lib/auth";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { eventRulesQuery } from "../lib/event_rules";
import { PILL_NEUTRAL } from "../lib/subscriptions";
import { whenGone } from "../lib/leave_guard";
import {
  EFFECT_WORDS,
  TYPES,
  copyDraft,
  correlationRulesQuery,
  deleteCorrelationRule,
  eventChoices,
  eventWords,
  originalOf,
  protocolWord,
  sideOf,
  typeOf,
  updateCorrelationRule,
  withinWords,
  type CorrelationChange,
  type CorrelationRule,
  type EventChoice,
} from "../lib/correlation_rules";

// Correlation rules (Catalog > Actions > Correlation rules, #3759): which alarm
// can cause which, and which events are only related. Each row has its switch. Every change, switching on or off,
// saving and deleting, is made from one dialog that previews it first (#4197).
// A shipped rule is read-only but for its switch, and Copy starts a rule of
// one's own from it. A rule rides rule:* like an event rule: any rule:read
// lists them, and every write takes a grant over the whole install. A preview
// lists alarms, so changing one needs alarm:read too.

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
                  body: (ctx) => <CorrelationForm shipped={() => (rules.data ?? []).filter((r) => r.official)} names={() => (rules.data ?? []).map((r) => r.name)} onSaved={ctx.select} />,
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
