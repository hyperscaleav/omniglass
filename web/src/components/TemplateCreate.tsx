import { For, Show, createMemo, createSignal, type JSX } from "solid-js";
import { useQuery } from "@tanstack/solid-query";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import FieldRow from "./FieldRow";
import InfoTip from "./InfoTip";
import SegmentedControl from "./ui/SegmentedControl";
import TemplatePreview from "./TemplatePreview";
import StartFromTemplateForm from "./StartFromTemplateForm";
import { RotateCcw } from "./icons";
import { byLabel, entityLabel } from "../lib/entities";
import { describeError } from "../lib/format";
import { useMe, can } from "../lib/auth";
import { TEMPLATES_KEY, TEMPLATE_HINT, type TemplateKind, listTemplates, ofKinds, templateSummary } from "../lib/templates";

// The create dialogs' two ways in (#1329): from scratch (the kind's own form) or
// from a template. CreateModeChoice is the choice, offered only to a caller who
// may read templates; TemplateCreate is the template face: a picker of the
// kind's templates, what the chosen one creates (TemplatePreview, the same render
// the Templates panel shows), and only the inputs it needs (StartFromTemplateForm,
// the same form the Templates page opens), which binds the host's action rail.

export type CreateMode = "scratch" | "template" | "standard";

// The second way in: a template for a location, a standard for a system, none
// for a component, which starts from its product (ADR-3287). A template is
// offered to a caller who may read templates, a standard to one who may read
// standards.
export function useTemplateChoice(second?: "template" | "standard") {
  const me = useMe();
  const [mode, setMode] = createSignal<CreateMode>("scratch");
  // A kind with no second way in (a component, created from its product) offers none.
  const offered = () => !!second && can(me.data, second, "read");
  return { mode: () => (offered() ? mode() : "scratch"), setMode, offered, second };
}

export function CreateModeChoice(props: { mode: CreateMode; onChange: (m: CreateMode) => void; second?: "template" | "standard" }): JSX.Element {
  // A segmented choice, not two buttons: the form below owns the one primary
  // action, so the choice wears the tab chrome rather than an action intent.
  return (
    <div class="flex items-center gap-2" data-testid="create-mode">
      <SegmentedControl
        label="How to start"
        value={props.mode}
        onChange={(v) => props.onChange(v as CreateMode)}
        options={[
          { value: "scratch", label: "From scratch" },
          props.second === "standard" ? { value: "standard", label: "From a standard" } : { value: "template", label: "From a template" },
        ]}
      />
      <Show when={props.second !== "standard"}>
        <InfoTip label="templates" text={TEMPLATE_HINT} />
      </Show>
    </div>
  );
}

export default function TemplateCreate(props: { kind: TemplateKind; location?: string; onDone: (href: string) => void; onCancel?: () => void }): JSX.Element {
  const templates = useQuery(() => ({ queryKey: TEMPLATES_KEY, queryFn: listTemplates }));
  // byLabel stays here (#757): the template catalog is served by kind then name
  // from the binary, not by the SQL label rule, so the order is composed here.
  const options = createMemo(() => [...ofKinds(templates.data ?? [], [props.kind])].sort(byLabel));
  const [chosen, setChosen] = createSignal("");
  const picked = () => options().find((t) => t.name === chosen());
  return (
    <div class="flex flex-col gap-4" data-testid="template-create">
      <Show when={templates.error && !templates.data}>
        <div role="alert" class="alert alert-error alert-soft text-sm">
          <span class="flex-1">Could not read the templates: {describeError(templates.error)}</span>
          <Button size="xs" icon={RotateCcw} loading={templates.isFetching} onClick={() => void templates.refetch()}>Retry</Button>
        </div>
      </Show>
      <FieldRow
        label="Template"
        info="The examples this release ships for this kind. What the chosen one creates shows below, read from the template itself."
        hint={templates.data && options().length === 0 ? "This release ships no templates of this kind." : undefined}
      >
        <select class="select select-bordered w-full" value={chosen()} onChange={(e) => setChosen(e.currentTarget.value)} disabled={templates.isPending}>
          <option value="" disabled>{templates.isPending ? "Loading templates..." : "Choose a template..."}</option>
          <For each={options()}>{(t) => <option value={t.name}>{entityLabel(t)} ({templateSummary(t)})</option>}</For>
        </select>
      </FieldRow>
      <Show when={picked()} keyed>
        {(t) => (
          <>
            <section class="flex flex-col gap-2 rounded-box border border-base-300 bg-base-200 p-3" data-testid="template-create-preview">
              <Eyebrow label="What it creates" hint="Read from the template itself. A system it carries gets a component for each slot its standard pins to one product; the rest land empty." />
              <Show when={t.description}><p class="text-sm text-base-content/70">{t.description}</p></Show>
              <TemplatePreview template={t} all={templates.data ?? []} />
            </section>
            <StartFromTemplateForm template={t} all={templates.data ?? []} location={props.location} onDone={props.onDone} onCancel={props.onCancel} />
          </>
        )}
      </Show>
    </div>
  );
}
