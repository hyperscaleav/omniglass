import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import FieldRow from "./FieldRow";
import ListProblems from "./ListProblems";
import Eyebrow from "./Eyebrow";
import LocationSelect from "./LocationSelect";
import SystemTypeSelect from "./SystemTypeSelect";
import { Plus } from "./icons";
import { useFormActions } from "../lib/formactions";
import { useMe, can } from "../lib/auth";
import { componentSlots } from "../lib/child_slots";
import { entityLabel } from "../lib/entities";
import { useLabelDraft } from "../lib/labeldraft";
import { nameStemError } from "../lib/validate";
import { standardsQuery } from "../lib/standards";
import { systemsQuery } from "../lib/systems";
import { componentsQuery } from "../lib/components";
import { fleetViewQuery } from "../lib/fleet";
import { systemTypesQuery } from "../lib/system_types";
import { productsQuery } from "../lib/products";
import { componentTypesQuery } from "../lib/component_types";
import { locationValue, missingNeeds, needsOutpost } from "../lib/templates";
import { pushToast } from "../lib/toast";
import { bindSelectValue } from "../lib/selectvalue";
import {
  type StandardSystemDraft,
  createSystemFromStandard,
  createdNote,
  pick,
  preselect,
  slotCount,
  slotProducts,
  takesProducts,
  pickingNote,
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

// SystemFromStandardForm (#3289, #3291, ADR-3287): the create page's "From a
// standard" for a system, a walk of the standard's slots. Each slot offers
// the products it takes (its pins, else every product of a type it accepts),
// a single pin pre-selected, and may be left with no component, to staff
// afterwards. The system, its components and their assignments land in one
// write (POST /systems given slots). A refusal shows the API's own
// detail.
export default function SystemFromStandardForm(props: { location?: string; onDone: (href: string) => void; onCancel?: () => void }): JSX.Element {
  const me = useMe();
  const location = useCarriedLocation(props.location);
  const { standards, byName } = useHeldStandards();
  const systemTypes = useRead(systemTypesQuery);
  const products = useRead(productsQuery, () => can(me.data, "product", "read") && ([] as const));
  const types = useRead(componentTypesQuery, () => can(me.data, "component_type", "read") && ([] as const));
  const [d, setD] = createSignal<Omit<StandardSystemDraft, "location">>({ standard: "", systemType: "", name: "", label: "", outpost: "", products: {}, addresses: {} });
  const set = <K extends keyof Omit<StandardSystemDraft, "location">>(k: K, v: StandardSystemDraft[K]) => setD({ ...d(), [k]: v });
  // The label the platform will give when the Label field is left empty (#3314),
  // asked once a type or a name says enough to render one.
  const labelDraft = useLabelDraft(() => {
    const x = d();
    if (!x.systemType && !x.name.trim()) return null;
    return { kind: "system" as const, body: { system_type_id: x.systemType || undefined, standard_id: x.standard || undefined, name: x.name.trim() || undefined, location: location.value() || undefined } };
  });
  const { rows: declared, read: slotRead } = useHeldSlots(byName, () => d().standard);
  // A slot that holds systems takes no product (#3645), and one only a service
  // fits is filled when the service is linked (#3756), so the walk leaves both out.
  const slots = createMemo(() => { const all = declared(); return all && componentSlots(all).filter((s) => takesProducts(s, products.data ?? [], types.data ?? [])); });
  // The product each slot holds: the operator's pick, else the walk's pre-selection.
  const preset = createMemo(() => preselect(slots() ?? []));
  // Without the reads the walk offers products from, nothing is chosen and
  // the system lands with its slots empty.
  const pickNote = () => pickingNote(can(me.data, "product", "read"), can(me.data, "component_type", "read"));
  const chosen = createMemo(() => {
    const out: Record<string, string> = {};
    for (const r of slots() ?? []) out[r.name] = pickNote() ? "" : (d().products[r.name] ?? preset()[r.name] ?? "");
    return out;
  });
  const choiceOf = (alt?: string) => (alt ? `One way of answering ${alt.split("/")[0]}: ${alt.split("/")[1]}. Fill one alternate's slots.` : undefined);
  const staffed = createMemo(() => (slots() ?? []).filter((r) => !!chosen()[r.name]));
  // A product named as the slot select names it: its label, else its name.
  const productLabel = (name: string) => {
    const p = (products.data ?? []).find((x) => x.name === name);
    return p ? entityLabel(p) : name;
  };
  const mayAttach = () => can(me.data, "endpoint", "create");
  // Only a slot holding a product posts its addresses, so only those count.
  const liveAddresses = () => Object.fromEntries(staffed().map((r) => [r.name, d().addresses[r.name] ?? []]));
  const anyAddress = () => Object.values(liveAddresses()).some((l) => l.some((a) => !!a.trim()));
  // The component permissions are asked only when a slot is given a product.
  const missing = createMemo(() => missingNeeds([...standardSystemNeeds({ chosen: staffed().length > 0, address: anyAddress() })], (r, a) => can(me.data, r, a)));
  const noOutpost = () => needsOutpost({ outpost: d().outpost, addresses: liveAddresses() });
  const setAddress = (slot: string, i: number, count: number, v: string) => {
    const list = [...(d().addresses[slot] ?? Array.from({ length: count }, () => ""))];
    list[i] = v;
    set("addresses", { ...d().addresses, [slot]: list });
  };
  const { busy, err, submit } = useSubmit(async () => {
    const slotCount = (declared() ?? []).length; // read before the refetches below
    const made = await createSystemFromStandard(systemFromStandardBody({ ...d(), products: chosen(), location: location.value() }));
    await revalidated([systemsQuery.key, componentsQuery.key, standardsQuery.key, fleetViewQuery.key]);
    pushToast({ tone: "success", title: createdNote(made, slotCount) });
    return `/systems/${encodeURIComponent(made.id)}`;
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
      <FieldRow label="Standard" read={[["standards", standards]]} info="What the system is built to. Its slots follow, each to fill with a product or leave empty.">
        <select class="select select-bordered w-full" aria-label="Standard" value={d().standard} onChange={(e) => setD({ ...d(), standard: e.currentTarget.value, products: {}, addresses: {} })}>
          <option value="" disabled>{standards.isPending ? "Loading standards..." : "Choose a standard..."}</option>
          <For each={standards.data ?? []}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
        </select>
      </FieldRow>
      <Show when={d().standard}>
        <ListProblems reads={[slotRead, ["products", products], ["component types", types]]} />
      </Show>
      <Show when={d().standard && slots()}>
        <section class="flex flex-col gap-2" data-testid="standard-create-slots">
          <Eyebrow label="Slots" hint="Choose the product for each slot: its pinned products when it pins any, else any product of a type it accepts. A slot pinned to one product comes chosen. Leave a slot with no component to fill it later; the system reads short on it until then." />
          <Show when={(slots() ?? []).length > 0 && pickNote()}>
            <p class="text-sm text-base-content/70">{pickNote()}</p>
          </Show>
          <For each={slots() ?? []}>
            {(r) => (
              <FieldRow label={entityLabel(r)} info={choiceOf(r.alternate)} hint={slotCount(r) > 1 ? `${slotCount(r)} components` : undefined}>
                <select
                  ref={bindSelectValue(() => chosen()[r.name], () => products.data, () => types.data, () => slots())}
                  class="select select-bordered w-full"
                  aria-label={`Product for ${entityLabel(r)}`}
                  onChange={(e) => set("products", pick(slots() ?? [], chosen(), r.name, e.currentTarget.value))}
                >
                  <option value="">No component</option>
                  <For each={pickNote() ? [] : slotProducts(r, products.data ?? [], types.data ?? [])}>{(p) => <option value={p.name}>{entityLabel(p)}</option>}</For>
                </select>
              </FieldRow>
            )}
          </For>
        </section>
      </Show>
      <FieldRow label="Location" info="Where the system and its components sit. Optional.">
        <LocationSelect value={location.value()} onChange={location.set} addressOf={locationValue} enabled={location.readable()} rootLabel="None" />
      </FieldRow>
      <FieldRow label="System type" read={[["system types", systemTypes]]} info="What the system is for. Its name is minted from it when you leave the name empty.">
        <SystemTypeSelect types={systemTypes.data ?? []} value={d().systemType} onChange={(v) => set("systemType", v)} emptyLabel="Unclassified" />
      </FieldRow>
      <NameField value={d().name} onInput={(v) => set("name", v)} placeholder="minted from its type" info="Optional when a system type is chosen. Empty mints one from it." />
      <LabelField value={d().label} onInput={(v) => set("label", v)} placeholder={labelDraft.data?.label ?? ""} />
      <Show when={staffed().length > 0}>
        <Show when={mayAttach()} fallback={<NoAttach />}>
          <OutpostSelect value={d().outpost} onChange={(v) => set("outpost", v)} needed={noOutpost()} />
          <section class="flex flex-col gap-2">
            <Eyebrow label="Addresses" hint="One per component, by slot. A component given an address lands attached through its driver; the rest land unattached, to attach later." />
            <For each={staffed()}>
              {(r) => (
                <For each={Array.from({ length: slotCount(r) })} keyed={false}>
                  {(_, i) => (
                    <FieldRow label={slotCount(r) > 1 ? `${entityLabel(r)} ${i + 1}` : entityLabel(r)} hint={i === 0 ? productLabel(chosen()[r.name]) : undefined}>
                      <input
                        class="input input-bordered w-full font-data"
                        autocomplete="off"
                        placeholder="unattached"
                        value={(d().addresses[r.name] ?? [])[i] ?? ""}
                        onInput={(e) => setAddress(r.name, i, slotCount(r), e.currentTarget.value)}
                      />
                    </FieldRow>
                  )}
                </For>
              )}
            </For>
          </section>
        </Show>
      </Show>
    </form>
  );
}
