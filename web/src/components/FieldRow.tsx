import { Show, children, createMemo, createRenderEffect, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";
import InfoTip from "./InfoTip";
import ListProblems, { type Listed } from "./ListProblems";
import ProvenanceDot from "./ProvenanceDot";
import { CircleHelp } from "./icons";
import { IDENTITY_LABELS, type IdentityBinding } from "../lib/entities";
import { FieldLabelProvider } from "../lib/fieldlabel";

// FieldRow is the console's one form-field wrapper: a label above its control,
// with an optional (i) tooltip beside the label (and an optional docs link) and
// an optional hint below. The tooltip trigger sits OUTSIDE the <label> and the
// label associates to the control by id, so a labelable button never steals the
// control's accessible name. It is the edit-mode sibling of KVStacked (the
// read-only fact) and KVRow (the value row); the Variables / Secrets / TreeList
// blade forms all render their fields through it, so the field shape is defined
// once and cannot drift (it was reimplemented three times before).
type FieldRowBase = {
  // Tooltip text for the (i) affordance beside the label (optional).
  info?: string;
  // "Docs" link target inside the tooltip (optional; pairs with info).
  docHref?: string;
  // A help page for the field, opened from an icon beside the label.
  help?: string;
  // A hint rendered under the control (optional; distinct from the tooltip).
  hint?: string;
  // The lists the control offers choices from. One that could not load is
  // named under the control, with a Retry (#4490).
  read?: readonly Listed[];
  // What is wrong with what was typed, in plain words and saying what to type.
  // While it is set the control is marked (aria-invalid and its daisyUI error
  // class) and described by the message, so a form marks a bad field the same
  // way everywhere (#3903).
  error?: string;
  // The field's root, for a form that moves the focus to a failing field
  // (createFieldFocus finds the control inside).
  rootRef?: (el: HTMLDivElement) => void;
  // The name of the row this field's value comes from, when it comes from
  // somewhere that is not this row; empty (or absent) marks nothing. It is a
  // STRING rather than an element on purpose: an element in a prop compiles to
  // a getter, so it is rebuilt whenever anything the getter reads notifies, and
  // a mark whose data is derived from a query would be replaced under the
  // pointer on every refetch. A string cannot do that, since `Show` re-renders
  // on a change of truthiness and the name updates in place.
  provenance?: string;
  // Inline action buttons rendered INSIDE the field, in a daisyUI join with the
  // control: the lock/override affordance an identity field carries (#657), the
  // same family KVRow gives a value row (set / revert / copy / reveal). A join
  // reads as one bordered control, which is what "inside the field boundary"
  // means, and it is where the console already puts an in-field action.
  //
  // The wrapper is built HERE rather than taken from the caller, and that is
  // load-bearing: FieldRow labels the first ELEMENT it resolves from `children`,
  // so a caller passing its own `<div class="join">` would hand `for` to the div,
  // and a <label> pointing at a non-labelable element labels nothing at all.
  // Either way the buttons sit OUTSIDE the <label>, for the same reason the (i)
  // trigger does: a labelable button inside a <label> steals the control's
  // accessible name and swallows the click that should have focused the input.
  actions?: JSX.Element;
  // Label the field with the small-caps eyebrow instead of the form label style.
  // A blade field reads as a fact when it is not being edited (KVStacked, which
  // is eyebrow-labelled), so an eyebrow here is what keeps the label from
  // changing style the moment the pencil is clicked. Forms keep the default.
  eyebrow?: boolean;
  children: JSX.Element;
};

// A field either names one of the identity facts, taking its label from
// lib/entities, or carries a label of its own. The two are mutually exclusive,
// so "Name" cannot be typed onto a label field: on a create form the two
// sit adjacent, which is where they were swapped twice.
export type FieldRowProps =
  | (FieldRowBase & { label: string; bind?: never })
  | (FieldRowBase & { bind: IdentityBinding; label?: never });

// The daisyUI class that draws a control as wrong, by what the control is.
function errorClassOf(el: Element): string | null {
  if (el instanceof HTMLSelectElement) return "select-error";
  if (el instanceof HTMLTextAreaElement) return "textarea-error";
  if (!(el instanceof HTMLInputElement) || el.type === "checkbox") return null;
  return el.type === "file" ? "file-input-error" : "input-error";
}

export default function FieldRow(p: FieldRowProps): JSX.Element {
  const label = () => (p.bind ? IDENTITY_LABELS[p.bind] : p.label!);
  const id = createUniqueId();
  const labelId = `${id}-label`;
  // Resolve the control once. children() memoizes, so inspecting the node and
  // rendering it use the SAME instance (reading props.children twice would
  // re-resolve to a different element, leaving `for` pointing at a phantom id).
  // Solid JSX is eager DOM: the control is a live element, or several for a
  // fragment. Label the element so `<label for>` targets it and never pollutes
  // its accessible name.
  const resolved = children(() => <FieldLabelProvider value={labelId}>{p.children}</FieldLabelProvider>);
  // A composite control (TreeSelect: a group wrapping a Kobalte trigger button)
  // marks the one labelable part with data-field-target; the label points there,
  // since a <label for> aimed at the group div labels nothing.
  const control = createMemo(() => {
    const first = resolved.toArray().find((c): c is Element => c instanceof Element);
    return first?.querySelector("[data-field-target]") ?? first;
  });
  createRenderEffect(control, (c) => {
    if (c && !c.id) c.id = id;
  });
  const errorId = `${id}-error`;
  createRenderEffect(
    () => [control(), !!p.error] as const,
    ([c, bad]) => {
      if (!c) return;
      const errorClass = errorClassOf(c);
      if (bad) {
        if (errorClass) c.classList.add(errorClass);
        c.setAttribute("aria-invalid", "true");
        c.setAttribute("aria-describedby", errorId);
      } else if (c.getAttribute("aria-describedby") === errorId) {
        // Only take back what this effect put there: a control may mark itself.
        if (errorClass) c.classList.remove(errorClass);
        c.removeAttribute("aria-invalid");
        c.removeAttribute("aria-describedby");
      }
    },
  );
  return (
    <div ref={p.rootRef} class={["flex flex-col", { "gap-1": !p.eyebrow, "gap-1.5": !!p.eyebrow }]}>
      <span class="flex items-center gap-1.5">
        <label
          id={labelId}
          class={p.eyebrow ? "eyebrow" : "text-[12px] font-medium text-base-content/70"}
          for={control()?.id || id}
        >
          {label()}
        </label>
        {/*
          The provenance mark goes immediately after the label and BEFORE the
          (i), so a field that carries help text and one that does not put the
          dot at the same place, which is the position KVStacked's eyebrow can
          match. Like the (i) it sits outside the <label>: a labelable button in
          there steals the control's accessible name and kills the hover.
        */}
        <Show when={p.provenance}>
          {(from) => <ProvenanceDot label={label()} from={from()} />}
        </Show>
        <Show when={p.help}>
          {(href) => (
            <a class="og-tap flex-none text-faint hover:text-base-content" href={href()} target="_blank" rel="noreferrer" aria-label={`Help for ${label()}`}>
              <CircleHelp size={13} />
            </a>
          )}
        </Show>
        <Show when={p.info}><InfoTip text={p.info!} label={label()} href={p.docHref} hrefText="Docs" /></Show>
      </span>
      <Show when={p.actions !== undefined} fallback={resolved()}>
        <div class="join w-full">
          {resolved()}
          {p.actions}
        </div>
      </Show>
      <Show when={p.read}>{(r) => <ListProblems reads={r()} />}</Show>
      <Show when={p.error}><p id={errorId} class="text-xs text-error">{p.error}</p></Show>
      <Show when={p.hint}><span class="text-[11px] text-faint">{p.hint}</span></Show>
    </div>
  );
}
