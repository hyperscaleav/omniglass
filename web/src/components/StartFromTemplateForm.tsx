import { For, Show, createMemo, createSignal, type JSX } from "solid-js";
import { useQuery, useQueryClient } from "@tanstack/solid-query";
import FieldRow from "./FieldRow";
import { Plus } from "./icons";
import { useFormActions } from "../lib/formactions";
import { useMe, can } from "../lib/auth";
import { describeError } from "../lib/format";
import { byLabel, entityLabel } from "../lib/entities";
import { nameStemError } from "../lib/validate";
import { LOCATIONS_KEY, listLocations } from "../lib/locations";
import { OUTPOSTS_KEY, listOutposts } from "../lib/outposts";
import { STANDARDS_KEY, listStandards } from "../lib/standards";
import {
  type StandardDraft,
  type Template,
  createStandardFromTemplate,
  standardBody,
  landingHref,
  missingNeeds,
  permText,
  locationRef,
  startNeeds,
} from "../lib/templates";
import { standardSlots, standardSlotsKey } from "../lib/system_slots";
import { findCatalogRow } from "../lib/catalog_key";

// StartFromTemplateForm (#1329): the "Start from this template" form a Drawer
// hosts for a standard template, the one kind (ADR-3287), posting POST
// /standards:createFromTemplate. What lands is a standard the operator owns; a
// refusal shows the API's own detail, and nothing lands. A success hands back
// the standard's address with the template's name riding along as ?from=, so
// its panel can say it is now the operator's. The form's shared pieces (the
// submit lifecycle, the location and outpost pickers, the name and label
// fields) are exported for the system create's From a standard
// (SystemFromStandardForm).

export type StartFormProps = { template: Template; all: Template[]; onDone: (href: string) => void; onCancel?: () => void };

export default function StartFromTemplateForm(props: StartFormProps): JSX.Element {
  return <StandardForm {...props} />;
}

export function ErrorAlert(props: { err: string | null }): JSX.Element {
  return (
    <Show when={props.err}>
      <div role="alert" data-testid="start-error" class="alert alert-error alert-soft text-sm"><span>{props.err}</span></div>
    </Show>
  );
}

// The submit lifecycle every form shares: busy, the refusal, and the hand-off.
export function useSubmit(run: () => Promise<string>, onDone: (href: string) => void) {
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const submit = async () => {
    setBusy(true);
    setErr(null);
    try {
      onDone(await run());
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  };
  return { busy, err, submit };
}

// The location picker's state: offered by dotted path (lib/templates locationValue),
// defaulting to the place a create flow carried until the operator picks.
export function useCarriedLocation(carried?: string) {
  const me = useMe();
  const locations = useQuery(() => ({ queryKey: LOCATIONS_KEY, queryFn: listLocations, enabled: can(me.data, "location", "read") }));
  const [chosen, setChosen] = createSignal<string | null>(null);
  const value = () => chosen() ?? locationRef(locations.data ?? [], carried);
  return { value, set: (v: string) => setChosen(v), readable: () => can(me.data, "location", "read") };
}

// The standards the fleet holds, by name: what decides whether a start creates
// one from its template (and so needs standard:create) and whose slots a system is staffed to.
export function useHeldStandards() {
  const standards = useQuery(() => ({ queryKey: STANDARDS_KEY, queryFn: listStandards }));
  // A bare name, read as the search path reads it: the fleet's own (local)
  // standard of that name before a shipped one.
  const byName = (name: string) => findCatalogRow(standards.data, name);
  return { standards, byName, held: (name: string) => !!byName(name) };
}

// The slots of the fleet's own standard of that name, when it holds one: a
// system is staffed to those, not to the template's copy. Undefined while it
// is not held (the plan creates it from the template's) or not yet read.
export function useHeldSlots(byName: (name: string) => { namespace: string; id: string } | undefined, name: () => string) {
  const held = () => byName(name());
  const slots = useQuery(() => ({
    queryKey: standardSlotsKey(held()?.id ?? ""),
    queryFn: () => standardSlots({ namespace: held()!.namespace, id: held()!.id }),
    enabled: !!held(),
  }));
  return () => (held() ? slots.data : undefined);
}

// What the form still lacks to start, given its own choices; an alert names
// it and the submit is refused until it is empty.
function useMissing(props: StartFormProps) {
  const me = useMe();
  return createMemo(() => missingNeeds(startNeeds(props.template), (r, a) => can(me.data, r, a)));
}

export function MissingAlert(props: { missing: readonly (readonly [string, string])[] }): JSX.Element {
  return (
    <Show when={props.missing.length > 0}>
      <div role="alert" data-testid="start-missing" class="alert alert-warning alert-soft text-sm">
        <span>Starting this as filled in needs {permText([...props.missing])}.</span>
      </div>
    </Show>
  );
}

export function OutpostSelect(props: { value: string; onChange: (v: string) => void; needed: boolean }): JSX.Element {
  const me = useMe();
  const outposts = useQuery(() => ({ queryKey: OUTPOSTS_KEY, queryFn: listOutposts, enabled: can(me.data, "outpost", "read") }));
  // byLabel stays here (#757): ListNodes serves `order by name`, so the label
  // order the picker reads is composed client-side.
  const sorted = createMemo(() => [...(outposts.data ?? [])].sort(byLabel));
  return (
    <FieldRow
      label="Outpost"
      info="The outpost an attached endpoint is placed on, so its collection reaches the component. Needed only when you give an address."
      hint={props.needed ? "An address needs an outpost to place its endpoint on." : undefined}
    >
      <select class="select select-bordered w-full" classList={{ "select-error": props.needed }} value={props.value} onChange={(e) => props.onChange(e.currentTarget.value)}>
        <option value="">None</option>
        <For each={sorted()}>{(n) => <option value={n.name}>{entityLabel(n)}</option>}</For>
      </select>
    </FieldRow>
  );
}

export function NameField(props: { value: string; onInput: (v: string) => void; placeholder: string; info: string }): JSX.Element {
  const err = () => nameStemError(props.value.trim());
  return (
    <FieldRow bind="name" info={props.info} hint={err() ?? undefined}>
      <input class="input input-bordered w-full font-data" classList={{ "input-error": !!err() }} autocomplete="off" placeholder={props.placeholder} value={props.value} onInput={(e) => props.onInput(e.currentTarget.value)} />
    </FieldRow>
  );
}

export function LabelField(props: { value: string; onInput: (v: string) => void; placeholder: string }): JSX.Element {
  return (
    <FieldRow bind="label" info="What an operator reads. Optional.">
      <input class="input input-bordered w-full" autocomplete="off" placeholder={props.placeholder} value={props.value} onInput={(e) => props.onInput(e.currentTarget.value)} />
    </FieldRow>
  );
}

// --- standard --------------------------------------------------------------------

function StandardForm(props: StartFormProps): JSX.Element {
  const qc = useQueryClient();
  const { standards } = useHeldStandards();
  const missing = useMissing(props);
  const parentOf = () => props.template.standard?.parent ?? "";
  const [d, setD] = createSignal<StandardDraft>({ name: "", label: "", parent: "" });
  const set = (k: keyof StandardDraft, v: string) => setD({ ...d(), [k]: v });
  const options = createMemo(() => standards.data ?? []);
  const { busy, err, submit } = useSubmit(async () => {
    const made = await createStandardFromTemplate(standardBody(props.template.name, d()));
    await qc.invalidateQueries({ queryKey: STANDARDS_KEY });
    return landingHref("/standards", props.template.name, { open: made.name });
  }, props.onDone);
  useFormActions().bind({
    submitLabel: "Create standard",
    submitIcon: Plus,
    cancel: props.onCancel,
    submit: () => void submit(),
    busy,
    disabled: () => missing().length > 0 || !!nameStemError(d().name.trim()),
  });
  return (
    <form class="flex flex-col gap-4" data-testid="start-form-standard" onSubmit={(e) => { e.preventDefault(); void submit(); }}>
      <ErrorAlert err={err()} />
      <MissingAlert missing={missing()} />
      <NameField value={d().name} onInput={(v) => set("name", v)} placeholder={props.template.name} info="The standard's name. Empty takes the template's; a second standard from the same template needs a name of its own." />
      <LabelField value={d().label} onInput={(v) => set("label", v)} placeholder={props.template.label} />
      <Show when={parentOf()}>
        <FieldRow label="Variant of" info="This template is a variant: it hangs off a standard you hold. The default is yours named for the template's parent.">
          <select class="select select-bordered w-full" aria-label="Variant of" value={d().parent} onChange={(e) => set("parent", e.currentTarget.value)}>
            <option value="">Yours named {parentOf()}</option>
            <For each={options()}>{(s) => <option value={s.name}>{entityLabel(s)}</option>}</For>
          </select>
        </FieldRow>
      </Show>
    </form>
  );
}

// Without endpoint:create nothing attaches: the address fields are not offered,
// and the field that would hold them says why.
export function NoAttach(): JSX.Element {
  return (
    <FieldRow label="Address" info="Attaching writes an endpoint, which needs endpoint:create. Without it everything lands unattached, for someone who holds it to attach later.">
      <input class="input input-bordered w-full font-data" disabled placeholder="lands unattached (attaching needs endpoint:create)" />
    </FieldRow>
  );
}
