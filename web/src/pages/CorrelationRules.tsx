import { For, Show, createContext, createEffect, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import KVStacked from "../components/KVStacked";
import Eyebrow from "../components/Eyebrow";
import InfoTip from "../components/InfoTip";
import CatalogKey from "../components/CatalogKey";
import Switch from "../components/ui/Switch";
import Truncate from "../components/ui/Truncate";
import { identityColumn } from "../components/IdentityCell";
import CorrelationChangeDialog, { type Applied } from "../components/CorrelationChange";
import CorrelationForm, { CORRELATION_HINTS, TYPE_CARDS } from "../components/CorrelationForm";
import CorrelationPicture from "../components/CorrelationPicture";
import { eventOptions, sentence, withNames } from "../lib/correlation_form";
import { propertiesQuery } from "../lib/properties";
import { eventTypesQuery } from "../lib/event_types";
import { severityLevelsQuery } from "../lib/severity";
import { Copy, Pencil, Trash } from "../components/icons";
import { entityLabel } from "../lib/entities";
import { can, canFleet, useMe } from "../lib/auth";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import { eventRulesQuery } from "../lib/event_rules";
import { PILL_NEUTRAL } from "../lib/subscriptions";
import { whenGone } from "../lib/leave_guard";
import {
  TYPES,
  copyDraft,
  correlationDraftFrom,
  correlationRulesQuery,
  deleteCorrelationRule,
  eventChoices,
  eventWords,
  originalOf,
  protocolWord,
  sideOf,
  typeOf,
  updateCorrelationRule,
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

// EventCell is one side of a rule: each event as a person knows it, with the
// value it reads small under it when there is one event.
function EventCell(p: { choices: EventChoice[]; events: CorrelationRule["event"] }): JSX.Element {
  const words = () => p.events.map((e) => eventWords(p.choices, e));
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <Truncate class="text-[13px]" text={sideName(p.choices, p.events)} />
      {/* A value no event rule names shows once. */}
      <Show when={words().length === 1 && words()[0]!.under}>
        {(under) => <span class={["truncate text-[11px] text-faint", { "font-data": !p.events[0]!.event_type }]}>{under()}</span>}
      </Show>
    </span>
  );
}

const sideName = (choices: EventChoice[], events: CorrelationRule["event"]): string => events.map((e) => eventWords(choices, e).name).join(" or ");
const values = (r: CorrelationRule): string[] => [...r.event, ...r.related_event].map((e) => e.sample_key || e.event_type || "");

function WhereCell(p: { rule: CorrelationRule }): JSX.Element {
  const protocols = () => (p.rule.relationship.protocols ?? []).map(protocolWord).join(", ");
  return (
    <span class="flex min-w-0 flex-col leading-snug">
      <span class="truncate text-[13px]">{sideOf(p.rule.relationship.side).label}</span>
      <Show when={protocols()}>
        <Truncate class="text-[11px] text-faint" text={[...p.rule.event, ...p.rule.related_event].some((e) => e.same_port) ? `${protocols()}, same port` : protocols()} />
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
  const properties = useRead(propertiesQuery, () => [] as const, { retry: false });
  const choices = createMemo(() => eventChoices(eventRules.data ?? [], properties.data ?? []));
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
    { key: "event", label: "Event", width: "128px", sortVal: (r) => sideName(choices(), r.event), cell: (r) => <EventCell choices={choices()} events={r.event} /> },
    { key: "type", label: "Type", width: "94px", sortVal: (r) => r.type, cell: (r) => <span class="whitespace-nowrap text-[13px]">{typeOf(r.type).label}</span> },
    { key: "other", label: "Other event", width: "128px", sortVal: (r) => sideName(choices(), r.related_event), cell: (r) => <EventCell choices={choices()} events={r.related_event} /> },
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
              { key: "reads", type: "string", hint: "exact", get: (r) => values(r).join(" "), values: () => [...new Set(rows().flatMap(values))] },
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
                  body: (ctx) => <CorrelationForm rules={() => rules.data ?? []} onSaved={ctx.select} />,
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
              rules={() => rules.data ?? []}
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
            <KVStacked label="Type" hint={CORRELATION_HINTS.type} value={<span class="flex flex-col"><span>{typeOf(r().type).label}</span><span class="text-[12px] text-muted">{TYPE_CARDS.find((c) => c.type === r().type)?.means}</span></span>} />
            <Show when={r().copy_of}>
              {(name) => <div class="col-span-2"><KVStacked label="Copy of" hint={CORRELATION_HINTS.copyOf} value={<span class="font-data">{name()}</span>} /></div>}
            </Show>
          </div>
          <Show when={r().description}>
            <KVStacked label="Description" value={<span class="text-base-content/80">{r().description}</span>} />
          </Show>
          <RulePicture rule={r()} />
          <Show when={r().when}>
            <section class="flex flex-col gap-2" aria-label="Expression">
              <Eyebrow label="Expression" hint={CORRELATION_HINTS.when} />
              <code class="break-all font-data text-[12px] text-base-content/80" data-testid="correlation-when">{r().when}</code>
            </section>
          </Show>
        </div>
      )}
    </Show>
  );
}

// RulePicture is a saved rule as the form draws it, with nothing to press.
function RulePicture(p: { rule: CorrelationRule }): JSX.Element {
  const eventRules = useRead(eventRulesQuery);
  const eventTypes = useRead(eventTypesQuery, () => [] as const, { retry: false });
  const levels = useRead(severityLevelsQuery);
  const properties = useRead(propertiesQuery, () => [] as const, { retry: false });
  const draft = createMemo(() => correlationDraftFrom(p.rule));
  const events = createMemo(() => withNames(eventOptions(eventRules.data ?? [], eventTypes.data ?? []), [...draft().upper, ...draft().lower].map((l) => l.value), properties.data ?? []));
  return (
    <div class="flex flex-col gap-3">
      <CorrelationPicture draft={draft()} known={{ events: events(), rules: eventRules.data ?? [], levels: levels.data ?? [] }} />
      <p class="text-sm leading-relaxed" data-testid="correlation-sentence">
        <For each={sentence(draft(), events())} keyed={false}>
          {(part) => <span class={{ "font-semibold": !!part().event }}>{part().text}</span>}
        </For>
      </p>
    </div>
  );
}
