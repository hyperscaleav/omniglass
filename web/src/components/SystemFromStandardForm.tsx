import { For, Index, Show, createMemo, createSignal, type JSX } from "solid-js";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import FieldRow from "./FieldRow";
import Eyebrow from "./Eyebrow";
import LocationSelect from "./LocationSelect";
import SystemTypeSelect from "./SystemTypeSelect";
import { Plus } from "./icons";
import { useFormActions } from "../lib/formactions";
import { useMe, can } from "../lib/auth";
import { entityLabel } from "../lib/entities";
import { nameStemError } from "../lib/validate";
import { STANDARDS_KEY } from "../lib/standards";
import { SYSTEMS_KEY } from "../lib/systems";
import { COMPONENTS_KEY } from "../lib/components";
import { FLEET_VIEW_KEY } from "../lib/fleet";
import { SYSTEM_TYPES_KEY, listSystemTypes } from "../lib/system_types";
import { locationValue, missingNeeds, needsOutpost } from "../lib/templates";
import { pushToast } from "../lib/toast";
import {
  type StandardSystemDraft,
  createSystemFromStandard,
  createdNote,
  pinnedFills,
  standardSystemNeeds,
  systemFromStandardBody,
} from "../lib/system_from_standard";
import {
  ErrorAlert,
  LabelField,
  MissingAlert,
  NameField,
  NoAttach,
  OutpostSelect,
  useCarriedLocation,
  useHeldSlots,
  useHeldStandards,
  useSubmit,
} from "./StartFromTemplateForm";

// SystemFromStandardForm (#3291, ADR-3287): the create page's "From a standard"
// for a system. Choose a standard the fleet holds; the slots it pins to one
// product each get that component, the rest land empty to staff afterwards,
// and the system, its components and their assignments land in one write
// (POST /systems:createFromStandard). A refusal shows the API's own detail.
export default function SystemFromStandardForm(props: { location?: string; onDone: (href: string) => void; onCancel?: () => void }): JSX.Element {
  const qc = useQueryClient();
  const me = useMe();
  const location = useCarriedLocation(props.location);
  const { standards, byName } = useHeldStandards();
  const systemTypes = useQuery(() => ({ queryKey: SYSTEM_TYPES_KEY, queryFn: listSystemTypes }));
  const [d, setD] = createSignal<Omit<StandardSystemDraft, "location">>({ standard: "", systemType: "", name: "", label: "", outpost: "", addresses: {} });
  const set = <K extends keyof Omit<StandardSystemDraft, "location">>(k: K, v: StandardSystemDraft[K]) => setD({ ...d(), [k]: v });
  const slots = useHeldSlots(byName, () => d().standard);
  const fills = createMemo(() => pinnedFills(slots() ?? []));
  const staffed = createMemo(() => fills().filter((f) => f.count > 0));
  const empty = createMemo(() => fills().filter((f) => f.count === 0));
  const mayAttach = () => can(me.data, "endpoint", "create");
  const anyAddress = () => Object.values(d().addresses).some((l) => l.some((a) => !!a.trim()));
  const missing = createMemo(() => missingNeeds([...standardSystemNeeds(anyAddress())], (r, a) => can(me.data, r, a)));
  const noOutpost = () => needsOutpost(d());
  const setAddress = (slot: string, i: number, count: number, v: string) => {
    const list = [...(d().addresses[slot] ?? Array.from({ length: count }, () => ""))];
    list[i] = v;
    set("addresses", { ...d().addresses, [slot]: list });
  };
  const { busy, err, submit } = useSubmit(async () => {
    const made = await createSystemFromStandard(systemFromStandardBody({ ...d(), location: location.value() }));
    await Promise.all([
      qc.invalidateQueries({ queryKey: SYSTEMS_KEY }),
      qc.invalidateQueries({ queryKey: COMPONENTS_KEY }),
      qc.invalidateQueries({ queryKey: STANDARDS_KEY }),
      qc.invalidateQueries({ queryKey: FLEET_VIEW_KEY }),
    ]);
    pushToast({ tone: "success", title: createdNote(made) });
    return `/systems/${encodeURIComponent(made.system_id)}`;
  }, props.onDone);
  useFormActions().bind({
    submitLabel: "Create system",
    submitIcon: Plus,
    cancel: props.onCancel,
    submit: () => void submit(),
    busy,
    disabled: () => !d().standard || missing().length > 0 || noOutpost() || !!nameStemError(d().name.trim()) || (!d().name.trim() && !d().systemType),
  });
  return (
    <form class="flex flex-col gap-4" data-testid="create-from-standard" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <ErrorAlert err={err()} />
      <MissingAlert missing={missing()} />
      <FieldRow label="Standard" info="What the system is built to. Each slot it pins to one product gets that component.">
        <select class="select select-bordered w-full" aria-label="Standard" value={d().standard} onChange={(e) => setD({ ...d(), standard: e.currentTarget.value, addresses: {} })}>
          <option value="" disabled>{standards.isPending ? "Loading standards..." : "Choose a standard..."}</option>
          <For each={standards.data ?? []}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
        </select>
      </FieldRow>
      <Show when={d().standard && slots()}>
        <section class="flex flex-col gap-1.5" data-testid="standard-create-preview">
          <Eyebrow label="Components" hint="A slot pinned to one product gets that component, as many as the slot needs. Of a choice, one alternate is staffed." />
          <ul class="flex flex-col rounded-box border border-base-300 py-1 text-sm">
            <For each={staffed()}>
              {(f) => (
                <li class="flex items-center gap-2 px-3 py-1">
                  <span>{f.label}</span>
                  <span class="text-base-content/70">{f.product}</span>
                  <span class="ml-auto font-data tabular-nums text-xs text-faint">x{f.count}</span>
                </li>
              )}
            </For>
            <Show when={staffed().length === 0}><li class="px-3 py-1 text-faint">none</li></Show>
          </ul>
          <Show when={empty().length > 0}>
            <p class="text-xs text-faint" data-testid="standard-create-empty">No component: {empty().map((f) => f.label).join(", ")}.</p>
          </Show>
        </section>
      </Show>
      <FieldRow label="Location" info="Where the system and its components sit. Optional.">
        <LocationSelect value={location.value()} onChange={location.set} addressOf={locationValue} enabled={location.readable()} rootLabel="None" />
      </FieldRow>
      <FieldRow label="System type" info="What the system is for. Its name is minted from it when you leave the name empty.">
        <SystemTypeSelect types={systemTypes.data ?? []} value={d().systemType} onChange={(v) => set("systemType", v)} emptyLabel="Unclassified" />
      </FieldRow>
      <NameField value={d().name} onInput={(v) => set("name", v)} placeholder="minted from its type" info="Optional when a system type is chosen. Empty mints one from it." />
      <LabelField value={d().label} onInput={(v) => set("label", v)} placeholder="" />
      <Show when={staffed().length > 0}>
        <Show when={mayAttach()} fallback={<NoAttach />}>
          <OutpostSelect value={d().outpost} onChange={(v) => set("outpost", v)} needed={noOutpost()} />
          <section class="flex flex-col gap-2">
            <Eyebrow label="Addresses" hint="One per component, by slot. A component given an address lands attached through its driver; the rest land unattached, to attach later." />
            <For each={staffed()}>
              {(f) => (
                <Index each={Array.from({ length: f.count })}>
                  {(_, i) => (
                    <FieldRow label={f.count > 1 ? `${f.label} ${i + 1}` : f.label} hint={i === 0 ? f.product : undefined}>
                      <input
                        class="input input-bordered input-sm w-full font-data"
                        autocomplete="off"
                        placeholder="unattached"
                        value={(d().addresses[f.slot] ?? [])[i] ?? ""}
                        onInput={(e) => setAddress(f.slot, i, f.count, e.currentTarget.value)}
                      />
                    </FieldRow>
                  )}
                </Index>
              )}
            </For>
          </section>
        </Show>
      </Show>
    </form>
  );
}
