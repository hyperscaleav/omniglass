import { For, Show, createContext, createMemo, createSignal, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import { createStore } from "solid-js";
import { revalidated, useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import Drawer from "../components/Drawer";
import BladeTitle from "../components/BladeTitle";
import FieldRow from "../components/FieldRow";
import KVStacked from "../components/KVStacked";
import InfoTip from "../components/InfoTip";
import { identityColumn } from "../components/IdentityCell";
import { Pencil, Plus, Save, Trash, X } from "../components/icons";
import { entityLabel } from "../lib/entities";
import {
  type ServiceSchedule,
  type ScheduleDraft,
  WEEKDAYS,
  createServiceSchedule,
  deleteServiceSchedule,
  draftFromSchedule,
  emptyScheduleDraft,
  hoursSummary,
  scheduleCreateBody,
  scheduleUpdateBody,
  serviceSchedulesQuery,
  updateServiceSchedule,
  validateScheduleDraft,
} from "../lib/service_schedule";
import { useMe, canFleet, fleetView } from "../lib/auth";
import { useFormActions } from "../lib/formactions";
import { describeError } from "../lib/format";
import { type BladeDef, createBladeController, useBlades, useBladeEdit } from "../lib/blades";
import { OFFICIAL_LOCK, catalogLock } from "../lib/catalog";
import { confirmDelete } from "../lib/confirm";
import { catalogAddress, findCatalogRow } from "../lib/catalog_key";
import CatalogKey from "../components/CatalogKey";
import Button from "../components/Button";

// Service schedules (Catalog > Locations > Service schedules, #4172): the named
// hours a place or a system is in service. Each row is a schedule's hours in a
// line, its time zone and its origin. An operator schedule is created, edited and
// deleted here in a Drawer; the shipped "Always" is read-only. Reads are
// catalog-shaped, but a schedule's hours reach every place assigned it, so every
// write is judged on the caller's all-scope permissions (fleetView), like the
// other fleet catalogs. Where a schedule applies is set on the location or system.

export const SERVICE_SCHEDULE_HINTS = {
  schedules: "The hours a location or a system is in service, in one time zone, with the dates that differ. Assign one to the platform, a location or a system; the closest assignment wins.",
  name: "A lowercase kebab name, e.g. campus-hours. Renaming it carries every place assigned it.",
  zone: "The time zone the hours are read in, such as America/Denver. Daylight saving follows the zone.",
  week: "The open stretches for each weekday, as 24-hour times, such as 07:00 to 18:00. A day with none is closed. End a stretch at 24:00 for the end of the day.",
  dates: "A date that differs from the week: leave it without hours to close that day, or give it its own hours to open late or on a day that is usually closed.",
} as const;

function originBadge(official: boolean): JSX.Element {
  return official ? <span class="badge badge-ghost badge-sm">official</span> : <span class="badge badge-outline badge-sm">custom</span>;
}

const columns: FlatColumn<ServiceSchedule>[] = [
  identityColumn<ServiceSchedule>(),
  { key: "hours", label: "Hours", sortVal: (s) => hoursSummary(s.weekly), cell: (s) => <span class="text-sm">{hoursSummary(s.weekly)}</span> },
  { key: "zone", label: "Time zone", width: "170px", sortVal: (s) => s.time_zone, cell: (s) => <span class="font-data text-sm">{s.time_zone}</span> },
  { key: "official", label: "Origin", width: "84px", sortVal: (s) => String(s.official), cell: (s) => originBadge(s.official) },
];

type SchedulesUi = { openEdit: (name: string) => void };
const SchedulesUiContext = createContext<SchedulesUi | null>(null);

export default function ServiceSchedules(): JSX.Element {
  const me = useMe();
  const schedules = useRead(serviceSchedulesQuery);
  const rows = () => [...(schedules.data ?? [])].sort((a, b) => entityLabel(a).localeCompare(entityLabel(b)));
  const canCreate = () => canFleet(me.data, "service_schedule", "create");
  const blades = createBladeController();
  const [editing, setEditing] = createSignal<string | null>(null);
  const editRow = () => findCatalogRow(schedules.data, editing() ?? "");
  const backToBlade = (name: string) => {
    setEditing(null);
    blades.push({ kind: "service_schedule", id: name });
  };

  return (
    <SchedulesUiContext value={{ openEdit: (name) => { blades.close(); setEditing(name); } }}>
      <FlatList<ServiceSchedule>
        config={{
          entity: { name: "service schedule", plural: "service schedules" },
          rows,
          loading: () => schedules.isPending,
          error: () => schedules.error,
          filterKeys: [
            { key: "name", type: "string", hint: "substring", get: (s) => `${entityLabel(s)} ${catalogAddress(s)}`, values: () => [] },
            { key: "zone", type: "string", hint: "substring", get: (s) => s.time_zone, values: () => [] },
            { key: "official", type: "string", hint: "exact", get: (s) => (s.official ? "official" : "custom"), values: () => ["official", "custom"] },
          ],
          filterPlaceholder: "filter service schedules by name…",
          columns,
          empty: "No service schedules.",
          rowId: (s) => catalogAddress(s),
          rowFind: findCatalogRow,
          blades: { registry: { service_schedule: serviceScheduleBlade }, rootKind: "service_schedule", controller: blades },
          railExtra: () => (
            <span class="mr-1 inline-flex items-center gap-1.5 text-[12px] text-faint">
              What a schedule does
              <InfoTip label="service schedules" text={SERVICE_SCHEDULE_HINTS.schedules} />
            </span>
          ),
          create: canCreate()
            ? { label: "New service schedule", can: canCreate, body: (ctx) => <ScheduleForm mode="create" onSaved={ctx.select} /> }
            : undefined,
        }}
      />
      <Show when={editing() ? editRow() : undefined}>
        {(s) => (
          <Drawer open={true} onClose={() => backToBlade(s().name)} title={<span>Edit {entityLabel(s())}</span>}>
            <ScheduleForm mode="edit" schedule={s()} onSaved={(saved) => backToBlade(saved.name)} />
          </Drawer>
        )}
      </Show>
    </SchedulesUiContext>
  );
}

function useScheduleRow(name: string): () => ServiceSchedule | undefined {
  const schedules = useRead(serviceSchedulesQuery);
  return () => findCatalogRow(schedules.data, name);
}

function ServiceScheduleBladeTitle(p: { name: string }): JSX.Element {
  const row = useScheduleRow(p.name);
  return <BladeTitle row={row} fallback={p.name} />;
}

export const serviceScheduleBlade: BladeDef = {
  Title: (p) => <ServiceScheduleBladeTitle name={p.id} />,
  Body: (p) => <ServiceScheduleBladeBody name={p.id} />,
};

function ServiceScheduleBladeBody(p: { name: string }): JSX.Element {
  const me = useMe();
  const blades = useBlades();
  const ui = useContext(SchedulesUiContext) ?? undefined;
  const row = useScheduleRow(p.name);
  const [err, setErr] = createSignal<string | null>(null);
  const canUpdate = () => canFleet(me.data, "service_schedule", "update");
  const canDelete = () => canFleet(me.data, "service_schedule", "delete");

  async function remove(s: ServiceSchedule) {
    if (!(await confirmDelete({ kind: "service schedule", name: s.name, consequence: "The server refuses it while a platform, location or system is assigned it." }))) return;
    setErr(null);
    try {
      await deleteServiceSchedule(s);
      blades.close();
      await revalidated(serviceSchedulesQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  useBladeEdit().bind({
    primary: () => {
      const s = row();
      return s && !s.official && canUpdate() && ui ? { label: "Edit", icon: <Pencil size={15} />, onClick: () => ui.openEdit(s.name) } : undefined;
    },
    secondary: () => {
      const s = row();
      if (!s || s.official || !canDelete()) return [];
      return [{ label: "Delete", icon: <Trash size={15} />, tone: "danger", onClick: () => void remove(s) }];
    },
    locked: () => {
      const s = row();
      if (!s) return null;
      if (s.official) return OFFICIAL_LOCK;
      return canUpdate() ? null : catalogLock(s, fleetView(me.data), "service_schedule");
    },
  });

  return (
    <Show when={row()} fallback={<p class="text-sm text-faint">Service schedule not found.</p>}>
      {(s) => (
        <div class="flex flex-col gap-4">
          <Show when={err()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
          </Show>
          <div class="grid grid-cols-2 gap-3 text-sm">
            <KVStacked bind="name" value={<CatalogKey namespace={s().namespace} name={s().name} />} />
            <KVStacked label="Origin" value={originBadge(s().official)} />
            <KVStacked label="Time zone" value={<span class="font-data">{s().time_zone}</span>} />
          </div>
          <div class="flex flex-col gap-1" data-testid="schedule-week">
            <span class="text-[12px] font-medium uppercase tracking-wide text-faint">Week</span>
            <table class="table table-sm w-fit">
              <tbody>
                <For each={WEEKDAYS}>
                  {(d) => (
                    <tr>
                      <td class="pr-4">{d.long}</td>
                      <td class="font-data tabular-nums">{(s().weekly[d.key] ?? []).length === 0 ? "Closed" : (s().weekly[d.key] ?? []).map((x) => `${x.from} to ${x.to}`).join(", ")}</td>
                    </tr>
                  )}
                </For>
              </tbody>
            </table>
          </div>
          <Show when={(s().dates ?? []).length > 0}>
            <div class="flex flex-col gap-1" data-testid="schedule-dates">
              <span class="text-[12px] font-medium uppercase tracking-wide text-faint">Dates that differ</span>
              <table class="table table-sm w-fit">
                <tbody>
                  <For each={s().dates ?? []}>
                    {(x) => (
                      <tr>
                        <td class="pr-4 font-data tabular-nums">{x.date}</td>
                        <td class="font-data tabular-nums">{(x.hours ?? []).length === 0 ? "Closed" : (x.hours ?? []).map((h) => `${h.from} to ${h.to}`).join(", ")}</td>
                      </tr>
                    )}
                  </For>
                </tbody>
              </table>
            </div>
          </Show>
        </div>
      )}
    </Show>
  );
}

// ---- the form ----------------------------------------------------------------

const SCHEDULE_DEPENDENTS: string[] = [serviceSchedulesQuery.key];

// One day's (or one date's) stretches: a from and a to each, a way to add a stretch
// and a way to remove one. No stretch reads as closed.
function SpanRows(p: { spans: { from: string; to: string }[]; label: string; onChange: (fn: (spans: { from: string; to: string }[]) => void) => void; error?: string }): JSX.Element {
  return (
    <div class="flex flex-col gap-1">
      <div class="flex flex-wrap items-center gap-2">
        <Show when={p.spans.length === 0}><span class="text-sm text-faint">Closed</span></Show>
        <For each={p.spans}>
          {(sp, i) => (
            <span class="inline-flex items-center gap-1">
              <input
                aria-label={`${p.label} opens`}
                class="input input-bordered input-sm w-20 font-data"
                placeholder="09:00"
                value={sp.from}
                onInput={(e) => { const v = e.currentTarget.value; p.onChange((a) => { a[i()].from = v; }); }}
              />
              <span class="text-faint">to</span>
              <input
                aria-label={`${p.label} closes`}
                class="input input-bordered input-sm w-20 font-data"
                placeholder="17:00"
                value={sp.to}
                onInput={(e) => { const v = e.currentTarget.value; p.onChange((a) => { a[i()].to = v; }); }}
              />
              <Button intent="quiet" size="xs" square icon={X} label={`Remove ${p.label} stretch`} onClick={() => p.onChange((a) => { a.splice(i(), 1); })} />
            </span>
          )}
        </For>
        <Button intent="quiet" size="sm" onClick={() => p.onChange((a) => { a.push({ from: "09:00", to: "17:00" }); })}>Add hours</Button>
      </div>
      <Show when={p.error}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>
    </div>
  );
}

function zoneNames(): string[] {
  try {
    const f = (Intl as unknown as { supportedValuesOf?: (k: string) => string[] }).supportedValuesOf;
    const list = f ? f("timeZone") : [];
    return list.includes("UTC") ? list : ["UTC", ...list];
  } catch {
    return ["UTC"];
  }
}

function ScheduleForm(p: { mode: "create" | "edit"; schedule?: ServiceSchedule; onSaved: (s: ServiceSchedule) => void }): JSX.Element {
  const schedules = useRead(serviceSchedulesQuery);
  const all = () => schedules.data ?? [];
  const [d, setD] = createStore<ScheduleDraft>(p.schedule ? draftFromSchedule(p.schedule) : { ...emptyScheduleDraft(), time_zone: "UTC" });
  const [touched, setTouched] = createStore<Record<string, boolean>>({});
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  const errors = createMemo(() => validateScheduleDraft(d, all(), p.schedule?.name));
  const valid = () => Object.keys(errors()).length === 0;
  const shown = (k: string) => (touched[k] ? errors()[k] : undefined);
  const touch = (k: string) => setTouched((s) => { s[k] = true; });

  useFormActions().bind({
    submitLabel: p.mode === "create" ? "Create schedule" : "Save schedule",
    submitIcon: p.mode === "create" ? Plus : Save,
    submit: () => void submit(),
    busy,
    disabled: () => !valid(),
  });

  async function submit() {
    if (!valid()) {
      for (const k of Object.keys(errors())) touch(k);
      return;
    }
    setBusy(true);
    setFormErr(null);
    try {
      const saved = p.mode === "create" ? await createServiceSchedule(scheduleCreateBody(d)) : await updateServiceSchedule(p.schedule!, scheduleUpdateBody(d, p.schedule!));
      await revalidated(SCHEDULE_DEPENDENTS);
      p.onSaved(saved);
    } catch (e) {
      setFormErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const err = (k: string) => <Show when={shown(k)}>{(m) => <p class="text-[11px] text-error">{m()}</p>}</Show>;

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>
      <FieldRow bind="label">
        <input class="input input-bordered w-full" value={d.label} placeholder="Campus hours" onInput={(e) => setD((s) => { s.label = e.currentTarget.value; })} />
      </FieldRow>
      <FieldRow bind="name" info={SERVICE_SCHEDULE_HINTS.name}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("name") }]}
          aria-required="true"
          value={d.name}
          placeholder="campus-hours"
          onInput={(e) => { setD((s) => { s.name = e.currentTarget.value; }); touch("name"); }}
        />
        {err("name")}
      </FieldRow>
      <FieldRow label="Time zone" info={SERVICE_SCHEDULE_HINTS.zone}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("time_zone") }]}
          aria-required="true"
          list="service-schedule-zones"
          value={d.time_zone}
          placeholder="America/Denver"
          onInput={(e) => { setD((s) => { s.time_zone = e.currentTarget.value; }); touch("time_zone"); }}
        />
        <datalist id="service-schedule-zones"><For each={zoneNames()}>{(z) => <option value={z} />}</For></datalist>
        {err("time_zone")}
      </FieldRow>
      <FieldRow label="Week" info={SERVICE_SCHEDULE_HINTS.week}>
        <div class="flex flex-col gap-2" data-testid="schedule-week-form">
          <For each={WEEKDAYS}>
            {(day) => (
              <div class="flex items-start gap-3">
                <span class="w-12 flex-none pt-1 text-sm">{day.short}</span>
                <SpanRows
                  label={day.long}
                  spans={d.weekly[day.key]}
                  error={errors()[day.key]}
                  onChange={(fn) => { setD((s) => { fn(s.weekly[day.key]); }); touch(day.key); }}
                />
              </div>
            )}
          </For>
        </div>
      </FieldRow>
      <FieldRow label="Dates that differ" info={SERVICE_SCHEDULE_HINTS.dates}>
        <div class="flex flex-col gap-2" data-testid="schedule-dates-form">
          <For each={d.dates}>
            {(x, i) => (
              <div class="flex items-start gap-3">
                <input
                  type="date"
                  aria-label="Date"
                  class="input input-bordered input-sm w-40 font-data"
                  value={x.date}
                  onInput={(e) => { const v = e.currentTarget.value; setD((s) => { s.dates[i()].date = v; }); touch(`date:${i()}`); }}
                />
                <SpanRows
                  label={x.date || "Date"}
                  spans={x.hours}
                  error={errors()[`date:${i()}`]}
                  onChange={(fn) => { setD((s) => { fn(s.dates[i()].hours); }); touch(`date:${i()}`); }}
                />
                <Button intent="quiet" size="xs" square icon={X} label="Remove date" onClick={() => setD((s) => { s.dates.splice(i(), 1); })} />
              </div>
            )}
          </For>
          <div>
            <Button intent="quiet" size="sm" onClick={() => setD((s) => { s.dates.push({ date: "", hours: [] }); })}>Add date</Button>
          </div>
        </div>
      </FieldRow>
    </form>
  );
}
