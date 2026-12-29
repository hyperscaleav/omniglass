import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { type Read, revalidated, useRead } from "../lib/read";
import FieldRow from "./FieldRow";
import Eyebrow from "./Eyebrow";
import Button from "./Button";
import { Plus, RotateCcw } from "./icons";
import { useFormActions } from "../lib/formactions";
import { can, useMe } from "../lib/auth";
import { describeError } from "../lib/format";
import { entityLabel } from "../lib/entities";
import { componentsQuery } from "../lib/components";
import { locationsQuery } from "../lib/locations";
import LocationSelect from "./LocationSelect";
import { standardsQuery } from "../lib/standards";
import { systemTypesQuery } from "../lib/system_types";
import { useLabelDraft } from "../lib/labeldraft";
import {
  addSimSystem,
  addSystemBody,
  planShortfall,
  simPlanQuery,
  simulationQuery,
  validateAddSystem,
  type AddSimSystemResult,
  type AddSystemDraft,
  type SimSlotFill,
  type SimSystemPlan,
} from "../lib/simulation";
import Tooltip from "./ui/Tooltip";

// AddSimSystemForm (#913): the add-simulated-system form the Drawer hosts. The
// operator picks where it is served, the standard it is built to, its type, and
// optionally where it sits and its name; the server staffs each of the
// standard's slots with a simulated product and creates the system and every
// component in one transaction. Choosing a standard reads the plan first, so
// the operator sees what the system will hold, and which slots it will be
// short, before anything is created.
export default function AddSimSystemForm(props: { outposts: string[]; close: () => void; onAdded: (r: AddSimSystemResult) => void }) {
  const me = useMe();
  const canReadLocations = () => can(me.data, "location", "read");
  const standards = useRead(standardsQuery);
  const types = useRead(systemTypesQuery);
  const locations = useRead(locationsQuery, () => canReadLocations() && ([] as const));
  const [draft, setDraft] = createSignal<AddSystemDraft>({
    outpost: props.outposts.length === 1 ? props.outposts[0] : "",
    standard: "",
    system_type: "",
    name: "",
    location: "",
  });
  const plan = useRead(simPlanQuery, () => !!draft().standard && ([draft().standard] as const), { retry: false });
  const [touched, setTouched] = createSignal<Partial<Record<keyof AddSystemDraft, boolean>>>({});
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  // The label the system will get, since the form leaves it to the platform (#3314).
  const labelDraft = useLabelDraft(() => {
    const d = draft();
    if (!d.system_type) return null;
    return { kind: "system" as const, body: { system_type_id: d.system_type, standard_id: d.standard || undefined, name: d.name.trim() || undefined, location: d.location || undefined } };
  });
  const errors = createMemo(() => validateAddSystem(draft()));
  const shown = (k: keyof AddSystemDraft) => (touched()[k] ? errors()[k] : undefined);
  const set = (k: keyof AddSystemDraft, v: string) => {
    setDraft({ ...draft(), [k]: v });
    setTouched({ ...touched(), [k]: true });
  };
  // Nothing to create until the plan has answered with at least one component.
  const planReady = () => !!draft().standard && !!plan.data && plan.data.standard === draft().standard && plan.data.components > 0;
  const standardOptions = createMemo(() => standards.data ?? []);
  const typeOptions = createMemo(() => types.data ?? []);

  useFormActions().bind({
    submitLabel: "Add system",
    submitIcon: Plus,
    submit: () => void submit(),
    busy,
    disabled: () => Object.keys(errors()).length > 0 || !planReady(),
    cancel: props.close,
  });

  async function submit() {
    if (Object.keys(errors()).length) {
      setTouched({ outpost: true, standard: true, system_type: true, name: true, location: true });
      return;
    }
    if (!planReady()) return;
    setBusy(true);
    setErr(null);
    const d = draft();
    try {
      const r = await addSimSystem(d.outpost, addSystemBody(d));
      await revalidated([simulationQuery.keyFor(), componentsQuery.key]);
      props.onAdded(r);
      props.close();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <form class="flex flex-col gap-4" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm" data-testid="add-system-error"><span>{err()}</span></div>
      </Show>
      <FieldRow label="Outpost" info="The outpost whose simulator serves the system's components. Their endpoints are placed on this outpost, so this outpost's collection polls them." hint={shown("outpost")}>
        <select class="select select-bordered w-full font-data" aria-required="true" value={draft().outpost} onChange={(e) => set("outpost", e.currentTarget.value)} disabled={busy()}>
          <option value="" disabled>Choose an outpost...</option>
          <For each={props.outposts}>{(n) => <option value={n}>{n}</option>}</For>
        </select>
      </FieldRow>
      <LoadError what="the standards" query={standards} testid="standards-error" />
      <FieldRow
        label="Standard"
        info="The contract the system is built to. Its slots say which components a system of this standard holds and how many; each slot is staffed with the first simulated product that fits it, and where the standard offers a choice, one alternate is taken."
        hint={shown("standard") ?? (standards.data?.length === 0 ? "No standards yet: define one under Catalog, Standards." : undefined)}
      >
        <select class="select select-bordered w-full" aria-required="true" value={draft().standard} onChange={(e) => set("standard", e.currentTarget.value)} disabled={busy() || standards.isPending}>
          <option value="" disabled>{standards.isPending ? "Loading standards..." : "Choose a standard..."}</option>
          <For each={standardOptions()}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
        </select>
      </FieldRow>
      <Show when={draft().standard}>
        <PlanPreview
          plan={plan.data?.standard === draft().standard ? plan.data : undefined}
          pending={plan.isPending}
          error={plan.error}
          retrying={plan.isFetching}
          onRetry={() => void plan.refetch()}
        />
      </Show>
      <LoadError what="the system types" query={types} testid="system-types-error" />
      <FieldRow
        label="System type"
        info="What kind of system this is. The type also mints the system's name when none is given."
        hint={shown("system_type") ?? (types.data?.length === 0 ? "No system types yet: define one under Catalog, System types." : undefined)}
      >
        <select class="select select-bordered w-full" aria-required="true" value={draft().system_type} onChange={(e) => set("system_type", e.currentTarget.value)} disabled={busy() || types.isPending}>
          <option value="" disabled>{types.isPending ? "Loading types..." : "Choose a type..."}</option>
          <For each={typeOptions()}>{(t) => <option value={t.name}>{entityLabel(t)}</option>}</For>
        </select>
      </FieldRow>
      <Show when={canReadLocations()}>
        <LoadError what="the locations" query={locations} testid="locations-error" />
        <FieldRow label="Location" info="Where the system and its components sit. Optional: an unplaced system is still served and collected.">
          <LocationSelect value={draft().location} onChange={(v) => set("location", v)} addressOf={(l) => l.path || l.name} rootLabel="(unplaced)" disabled={busy()} />
        </FieldRow>
      </Show>
      <FieldRow bind="name" info="Optional. Lowercase letters, digits and hyphens; left empty, a name is minted from the system type. Component names are minted the same way, and each gets the lowest free address in the simulated block." hint={shown("name")}>
        <input
          class={["input input-bordered w-full font-data", { "input-error": !!shown("name") }]}
          autocomplete="off"
          placeholder="minted from the type"
          value={draft().name}
          onInput={(e) => set("name", e.currentTarget.value)}
          disabled={busy()}
        />
      </FieldRow>
      <Show when={labelDraft.data?.label}>
        {(l) => (
          <FieldRow bind="label" hint="Rendered by the platform from a label rule.">
            <input class="input input-bordered input-locked w-full" readonly value={l()} data-testid="sim-system-label" aria-label="Label the system will get" />
          </FieldRow>
        )}
      </Show>
    </form>
  );
}

const PILL_WARN = "badge badge-sm badge-soft badge-warning";

// LoadError: a list a select depends on could not be read; says so, with a
// retry, instead of leaving the select silently empty.
function LoadError(props: { what: string; query: Read<unknown>; testid: string }): JSX.Element {
  return (
    <Show when={props.query.error && !props.query.data}>
      <div role="alert" class="alert alert-error alert-soft text-sm" data-testid={props.testid}>
        <span class="flex-1">Could not read {props.what}: {describeError(props.query.error)}</span>
        <Button reads size="xs" icon={RotateCcw} loading={props.query.isFetching} onClick={() => void props.query.refetch()}>Retry</Button>
      </div>
    </Show>
  );
}

// PlanPreview: what the chosen standard's system will hold, slot by slot, read
// from the plan before anything is created.
function PlanPreview(props: { plan?: SimSystemPlan; pending: boolean; error: unknown; retrying: boolean; onRetry: () => void }): JSX.Element {
  const short = () => planShortfall(props.plan);
  return (
    <section class="rounded-box border border-base-300 bg-base-200" data-testid="sim-plan" aria-live="polite">
      <div class="flex items-center gap-3 border-b border-base-300 px-3 py-2">
        <Eyebrow
          label="Plan"
          hint="What the system will hold: each of the standard's slots, the simulated product it gets and how many. A short slot is one no simulated product fits; the system is created without it and reads as short of quorum, the same gap a real system missing a component shows."
        />
        <Show when={props.plan}>
          {(p) => (
            <span class="ml-auto flex items-center gap-2 text-xs">
              <Show when={short().slots.length > 0}>
                <span class={PILL_WARN} data-testid="plan-short-count">{short().slots.length} short</span>
              </Show>
              <span class="font-data tnum font-semibold" data-testid="plan-total">{p().components}</span>
              <span class="text-muted">{p().components === 1 ? "component" : "components"}</span>
            </span>
          )}
        </Show>
      </div>
      <Show when={props.error && !props.plan}>
        <div role="alert" class="alert alert-error alert-soft m-3 text-sm">
          <span class="flex-1">Could not plan the system: {describeError(props.error)}</span>
          <Button reads size="xs" icon={RotateCcw} loading={props.retrying} onClick={() => props.onRetry()}>Retry</Button>
        </div>
      </Show>
      <Show when={!props.plan && props.pending && !props.error}>
        <div class="flex flex-col gap-2 p-3" aria-busy="true">
          <For each={[0, 1, 2]}>{() => <div class="skeleton h-6 w-full" />}</For>
        </div>
      </Show>
      <Show when={props.plan}>
        {(p) => (
          <>
            <Show when={p().components === 0}>
              <div role="alert" class="alert alert-warning alert-soft m-3 text-sm" data-testid="plan-empty">
                <span>Nothing in this standard can be simulated: no slot has a simulated product that fits it.</span>
              </div>
            </Show>
            <table class="table table-fixed table-sm" data-testid="plan-slots" aria-label="Plan: each slot, its simulated product and count">
              <colgroup>
                <col style={{ width: "38%" }} />
                <col />
                <col style={{ width: "68px" }} />
              </colgroup>
              <thead>
                <tr>
                  <th>Slot</th>
                  <th>Product</th>
                  <th class="text-right">Count</th>
                </tr>
              </thead>
              <tbody>
                <For each={p().slots ?? []}>{(r) => <PlanRow slot={r} />}</For>
              </tbody>
            </table>
          </>
        )}
      </Show>
    </section>
  );
}

function PlanRow(props: { slot: SimSlotFill }) {
  const r = () => props.slot;
  const isShort = () => !r().product || (r().missing ?? 0) > 0;
  return (
    <tr data-testid="plan-slot" data-slot={r().slot} data-short={isShort() ? "true" : undefined}>
      <td>
        <span class="flex min-w-0 flex-col">
          <Tooltip as="span" class="truncate font-data text-xs" content={r().slot}>{r().slot}</Tooltip>
          <Show when={r().alternate}>
            <Tooltip as="span" class="truncate font-data text-[11px] text-faint" content={`Alternate taken: ${r().alternate}`}>{r().alternate}</Tooltip>
          </Show>
        </span>
      </td>
      <td>
        <Show
          when={!isShort()}
          fallback={
            <span class="flex min-w-0 flex-col items-start gap-0.5" data-testid="plan-short">
              <span class={PILL_WARN}>short {r().missing ?? 0}</span>
              <span class="text-[11px] leading-snug text-muted">{r().reason ?? "nothing simulated fits"}</span>
            </span>
          }
        >
          <Tooltip as="span" class="block truncate font-data text-xs text-base-content/70" content={r().product}>{r().product}</Tooltip>
        </Show>
      </td>
      <td class={["text-right font-data tnum text-sm", { "text-faint": isShort() }]}>{r().count}</td>
    </tr>
  );
}
