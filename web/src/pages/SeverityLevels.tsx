import { For, Show, createContext, createEffect, createMemo, createSignal, useContext } from "solid-js";
import { hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";
import { createStore } from "solid-js";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import { SeverityUsedBy } from "../components/CatalogUsage";
import InfoTip from "../components/InfoTip";
import SeverityBadge from "../components/SeverityBadge";
import { identityColumn } from "../components/IdentityCell";
import { Pencil, Plus, Save, Trash } from "../components/icons";
import { entityLabel } from "../lib/entities";
import {
  type LevelDraft,
  type LevelErrors,
  type HealthEffect,
  type SeverityLevel,
  SEVERITY_COLORS,
  createSeverityLevel,
  deleteSeverityLevel,
  draftFromLevel,
  emptyLevelDraft,
  levelCreateBody,
  levelUpdateBody,
  HEALTH_EFFECTS,
  deriveEffect,
  effectOf,
  rankPlace,
  readRank,
  severityBadge,
  severityLevelsQuery,
  updateSeverityLevel,
  validateLevelDraft,
} from "../lib/severity";
import { EVENT_RULES_KEY } from "../lib/event_rules";
import { LOCATION_HEALTH_PREFIX, SYSTEM_HEALTH_PREFIX, componentHealthsQuery, systemHealthsQuery } from "../lib/health";
import { COMPONENT_ALARMS_PREFIX } from "../lib/alarms";
import { fleetViewQuery } from "../lib/fleet";
import { componentsQuery } from "../lib/components";
import { useMe, canFleet, fleetView } from "../lib/auth";
import { useFormActions } from "../lib/formactions";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { OFFICIAL_LOCK, catalogLock } from "../lib/catalog";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import { whenGone } from "../lib/leave_guard";

// Severity levels (Catalog > Actions > Severity, #921): the ranked catalog an
// event rule raises at (#917), beside the rules. Each row is a level's rank, its
// label in its own color (the chip every alarm at it wears), whether an active
// alarm at it takes its component out, and its origin, worst first, the order an
// operator triages in. An operator level is created, renamed, relabelled,
// recolored, re-ranked and deleted here in a Drawer (#930). Reads are
// catalog-shaped (any grant), but a level's rank moves health fleet-wide, so
// every write is judged on the caller's all-scope permissions (fleetView), like
// an event rule's; official levels are read-only. The form teaches the rank: where the typed
// rank sits among the levels, and whether its alarms take a component out.

export const SEVERITY_HINTS = {
  levels:
    "How bad an alarm is. Every alarm, hand-raised or raised by a rule, names one of these levels; the console colors and sorts by it.",
  rank:
    "Higher is worse. The shipped levels are spaced ten apart, so a level of your own slots between two without renumbering.",
  effect:
    "What an open alarm at this level does to its own component, declared on the level and never implied by rank. None: the alarm is listed but the component stays healthy, and a system reads it as healthy too (a Warning is one). Degraded: the component reads degraded; it still counts as working in a slot, but not as healthy. Outage: the component reads outage, and no longer counts as working in a slot. Changing a level's effect recomputes the health of every component with an open alarm at it.",
  name: "A lowercase kebab name, e.g. major. Alarms and rules name the level by it; renaming it carries every alarm and rule with it.",
  color: "The hue every alarm at this level wears, from the console's palette.",
} as const;

// What an open alarm at the level does to its component, in one word. Only the
// outage wears a hue: a warning-toned "degrades" beside every lesser level
// competed with the level chips themselves.
const EFFECT_WORD: Record<HealthEffect, string> = { none: "no effect", degraded: "degrades", outage: "outage" };
function effectChip(l: SeverityLevel): JSX.Element {
  const e = effectOf(l);
  return e === "outage"
    ? <span class="badge badge-soft badge-error badge-sm">outage</span>
    : <span class="text-[12px] text-muted">{EFFECT_WORD[e]}</span>;
}

function originBadge(official: boolean): JSX.Element {
  return official
    ? <span class="badge badge-ghost badge-sm">official</span>
    : <span class="badge badge-outline badge-sm">custom</span>;
}

const columns: FlatColumn<SeverityLevel>[] = [
  identityColumn<SeverityLevel>(),
  { key: "rank", label: "Rank", width: "72px", sortVal: (l) => l.rank, cell: (l) => <span class="font-data tabular-nums">{l.rank}</span> },
  { key: "looks", label: "Looks like", width: "110px", cell: (l) => <SeverityBadge name={l.name} /> },
  { key: "effect", label: "Health effect", width: "120px", sortVal: (l) => HEALTH_EFFECTS.indexOf(effectOf(l)), cell: effectChip },
  { key: "official", label: "Origin", width: "84px", sortVal: (l) => String(l.official), cell: (l) => originBadge(l.official) },
];

// The page owns the edit Drawer: a blade's Edit closes the stack and opens it
// (a form never stacks over a blade), and saving or closing lands back on the
// level's blade (by its new name after a rename).
type LevelsUi = { openEdit: (name: string) => void };
const LevelsUiContext = createContext<LevelsUi | null>(null);

export default function SeverityLevels(): JSX.Element {
  const me = useMe();
  const levels = useRead(severityLevelsQuery);
  // Worst first.
  const rows = () => [...(levels.data ?? [])].sort((a, b) => b.rank - a.rank);
  const canCreate = () => canFleet(me.data, "severity_level", "create");
  const blades = createBladeController();
  const [editing, setEditing] = createSignal<string | null>(null);
  const editRow = () => findCatalogRow(levels.data, editing() ?? "");
  const backToBlade = (name: string) => {
    setEditing(null);
    blades.push({ kind: "severity_level", id: name });
  };

  return (
    <LevelsUiContext value={{ openEdit: (name) => { blades.close(); setEditing(name); } }}>
      <FlatList<SeverityLevel>
        config={{
          entity: { name: "severity level", plural: "severity levels" },
          rows,
          loading: () => levels.isPending,
          error: () => levels.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (l) => `${entityLabel(l)} ${catalogAddress(l)}`, values: () => [] },
            { key: "effect", type: "string", hint: "exact", get: (l) => effectOf(l), values: () => [...HEALTH_EFFECTS].reverse() },
            { key: "official", type: "string", hint: "exact", get: (l) => (l.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter severity levels by name…",
          columns,
          empty: "No severity levels.",
          rowId: (l) => catalogAddress(l),
          rowFind: findCatalogRow,
          blades: { registry: { severity_level: severityLevelBlade }, rootKind: "severity_level", controller: blades },
          railExtra: () => (
            <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
              What a level does
              <InfoTip label="severity levels" text={SEVERITY_HINTS.levels} />
            </span>
          ),
          create: canCreate()
            ? { label: "New severity level", can: canCreate, body: (ctx) => <LevelForm mode="create" onSaved={ctx.select} /> }
            : undefined,
        }}
      />
      <Show when={editing() ? editRow() : undefined}>
        {(l) => {
          // Closed while unanswered: the late answer moves nothing (#4180).
          const gone = whenGone();
          return (
            <Drawer open={true} onClose={() => backToBlade(l().name)} title={<span>Edit {entityLabel(l())}</span>}>
              <LevelForm mode="edit" level={l()} onSaved={(saved) => { if (!gone()) backToBlade(saved.name); }} />
            </Drawer>
          );
        }}
      </Show>
    </LevelsUiContext>
  );
}

function useLevelRow(name: string): () => SeverityLevel | undefined {
  const levels = useRead(severityLevelsQuery);
  return () => findCatalogRow(levels.data, name);
}

function SeverityLevelBladeTitle(p: { name: string }): JSX.Element {
  const row = useLevelRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

export const severityLevelBlade: BladeDef = {
  Title: (p) => <SeverityLevelBladeTitle name={p.id} />,
  Body: (p) => <SeverityLevelBladeBody name={p.id} />,
};

function SeverityLevelBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const ui = useContext(LevelsUiContext) ?? undefined;
  const row = useLevelRow(p.name);
  const [err, setErr] = createSignal<string | null>(null);
  const canUpdate = () => canFleet(me.data, "severity_level", "update");
  const canDelete = () => canFleet(me.data, "severity_level", "delete");

  async function remove(l: SeverityLevel) {
    if (!(await confirmDelete({ kind: "severity level", name: l.name, consequence: "The server refuses it while an alarm or a rule still names it." }))) return;
    setErr(null);
    try {
      await deleteSeverityLevel(l);
      blades.close();
      await revalidated(severityLevelsQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // An official level is read-only for everyone: the Edit / Delete pair greys
  // with the official sentence. An operator level offers Edit (the Drawer) and a
  // kebab Delete, each on its own permission; a caller holding neither sees the
  // pair greyed with what it needs.
  useBladeEdit().bind({
    primary: () => {
      const l = row();
      return l && !l.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(l.name) } : undefined;
    },
    secondary: () => {
      const l = row();
      if (!l || l.official || !canDelete()) return [];
      return [{ label: "Delete", icon: <Trash size={15} />, tone: "danger", onClick: () => void remove(l) }];
    },
    locked: () => {
      const l = row();
      if (!l) return null;
      if (l.official) return OFFICIAL_LOCK;
      return canUpdate() ? null : catalogLock(l, fleetView(me.data), "severity_level");
    },
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Severity level not found.</p>}>
      {(l) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={l().namespace} name={l().name} />} />
            <KVStacked label="Origin" value={originBadge(l().official)} />
            <KVStacked
              label="Rank"
              value={
                <span class="inline-flex items-center gap-1.5">
                  <span class="font-data tabular-nums">{l().rank}</span>
                  <InfoTip label="rank" text={SEVERITY_HINTS.rank} />
                </span>
              }
            />
            <KVStacked label="Looks like" value={<SeverityBadge name={l().name} />} />
            <KVStacked
              label="Health effect"
              value={
                <span class="inline-flex items-center gap-1.5">
                  {effectChip(l())}
                  <InfoTip label="health effect" text={SEVERITY_HINTS.effect} />
                </span>
              }
            />
            <KVStacked label="Color" value={<span class="font-data">{l().color}</span>} />
          </div>
          <SeverityUsedBy name={l().name} />
        </div>
      )}
    </Show>
  );
}

const EFFECT_OPTION: Record<HealthEffect, string> = {
  none: "None: listed, the component stays healthy",
  degraded: "Degraded: the component still works, but is not healthy",
  outage: "Outage: the component is not working",
};

// ---- the form ----------------------------------------------------------------

// The query prefixes a level write moves: the levels themselves, the rules
// naming them, every component's alarms, every system's and location's health,
// the fleet health results and the fleet view.
const LEVEL_DEPENDENTS: string[] = [
  severityLevelsQuery.key,
  EVENT_RULES_KEY,
  COMPONENT_ALARMS_PREFIX,
  SYSTEM_HEALTH_PREFIX,
  LOCATION_HEALTH_PREFIX,
  systemHealthsQuery.key,
  componentHealthsQuery.key,
  fleetViewQuery.key,
  componentsQuery.key,
];

// LevelForm authors a level, on create and on edit alike; a Drawer hosts it and
// draws its action rail. Every rule is judged in TypeScript (lib/severity), shown
// beside its field once touched, and gates the submit. Beside the rank it says,
// live, where the typed rank sits among the levels and what an alarm at it does.
function LevelForm(p: { mode: "create" | "edit"; level?: SeverityLevel; onSaved: (l: SeverityLevel) => void }): JSX.Element {
  const levels = useRead(severityLevelsQuery);
  const all = () => levels.data ?? [];
  // The level as the drawer opened on it, which a save compares with (#4182).
  const opened = p.level;
  const [d, setD] = createStore<LevelDraft>(opened ? draftFromLevel(opened) : emptyLevelDraft());
  const [touched, setTouched] = createStore<Record<string, boolean>>({});
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  const errors = createMemo<LevelErrors>(() => validateLevelDraft(d, all(), p.level?.name));
  const valid = () => Object.keys(errors()).length === 0;
  const shown = (k: keyof LevelErrors) => (touched[k] ? errors()[k] : undefined);
  const touch = (k: keyof LevelErrors) => setTouched((s) => { s[k] = true; });
  const rank = () => readRank(d.rank);
  createEffect(rank, (r) => {
    if (!effectTouched() && r !== null) setD((s) => { s.effect = deriveEffect(r); });
  });
  // Until the operator picks an effect, the server's default for the typed rank
  // is what they get; the picker starts there and says so.
  const [effectTouched, setEffectTouched] = createSignal(p.mode === "edit");

  useFormActions().bind({
    submitLabel: p.mode === "create" ? "Create level" : "Save level",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
    disabled: () => !valid(),
  });

  async function submit() {
    if (!valid()) {
      for (const k of Object.keys(errors())) touch(k as keyof LevelErrors);
      return;
    }
    setBusy(true);
    setFormErr(null);
    try {
      let saved = opened;
      if (p.mode === "create") saved = await createSeverityLevel(levelCreateBody(d));
      else {
        const body = levelUpdateBody(d, opened!);
        if (hasChanges(body)) saved = await updateSeverityLevel(opened!, body);
      }
      // A rename moves the name every alarm chip and rule reads, and a re-rank
      // can move a component across the outage line (the server recomputes
      // its health): every view that caches either is stale now.
      await revalidated(LEVEL_DEPENDENTS);
      p.onSaved(saved!);
    } catch (e) {
      setFormErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const err = (k: keyof LevelErrors) => (
    <Show when={shown(k)}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
  );

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" value={d.label} placeholder="Major" onInput={(e) => setD((s) => { s.label = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow bind="name" info={SEVERITY_HINTS.name}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("name") }]}
          aria-required="true"
          value={d.name}
          placeholder="major"
          onInput={(e) => { setD((s) => { s.name = e.currentTarget.value; }); touch("name"); }}
        />
        {err("name")}
      </FieldRow>
      <FieldRow label="Color" info={SEVERITY_HINTS.color}>
        <select
          ref={bindSelectValue(() => d.color, () => true)}
          class={["select select-bordered w-full", { "select-error": !!shown("color") }]}
          aria-required="true"
          onChange={(e) => { setD((s) => { s.color = e.currentTarget.value as LevelDraft["color"]; }); touch("color"); }}
        >
          <option value="" disabled>Choose a color…</option>
          <For each={SEVERITY_COLORS}>{(c) => <option value={c}>{c}</option>}</For>
        </select>
        {err("color")}
      </FieldRow>
      <div class="-mt-2 flex items-center gap-2 text-[12px] text-muted">
        Its alarms wear
        <span data-testid="level-preview" class={`badge badge-sm ${severityBadge(d.color || undefined)}`}>
          {d.label.trim() || d.name.trim() || "this level"}
        </span>
      </div>
      <FieldRow label="Rank" info={SEVERITY_HINTS.rank}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("rank") }]}
          aria-required="true"
          inputmode="numeric"
          placeholder="35"
          value={d.rank}
          onInput={(e) => { setD((s) => { s.rank = e.currentTarget.value; }); touch("rank"); }}
        />
        {err("rank")}
      </FieldRow>
      <Show when={rank()}>
        {(r) => (
          <span class="-mt-2 text-[12px] text-muted" data-testid="level-place">{rankPlace(r(), all(), p.level?.name)}</span>
        )}
      </Show>
      <FieldRow label="Health effect" info={SEVERITY_HINTS.effect}>
        <select
          ref={bindSelectValue(() => d.effect, () => true)}
          class="select select-bordered w-full"
          aria-label="Health effect"
          data-testid="level-effect"
          onChange={(e) => { setD((s) => { s.effect = e.currentTarget.value as HealthEffect; }); setEffectTouched(true); }}
        >
          <For each={HEALTH_EFFECTS}>{(e) => <option value={e}>{EFFECT_OPTION[e]}</option>}</For>
        </select>
      </FieldRow>
    </form>
  );
}
