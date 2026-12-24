import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Eyebrow from "./Eyebrow";
import Tooltip from "./ui/Tooltip";
import { entityLabel } from "../lib/entities";
import {
  type Template,
  type TemplateSlot,
  quorumText,
  valueText,
} from "../lib/templates";

// TemplatePreview (#1329): what a standard template creates, rendered from the
// template body itself, never a description of it: its slots (quorum, accepted
// types, pins), its choices and its contract lines. The standard template is
// the one kind (ADR-3287).

// A chip wraps, at its hyphens first, rather than run past the drawer's edge
// (#3920): a fixed-height, one-line badge made the Accepts column too wide.
const CHIP = "badge badge-ghost badge-sm h-auto max-w-full whitespace-normal wrap-break-word font-data";

export default function TemplatePreview(props: { template: Template }): JSX.Element {
  return (
    <Show when={props.template.standard}>{(s) => <StandardPreview standard={s()} />}</Show>
  );
}

function Chips(props: { items?: string[] | null; none: string }): JSX.Element {
  return (
    <Show when={(props.items ?? []).length > 0} fallback={<span class="text-faint">{props.none}</span>}>
      <span class="flex flex-wrap gap-1">
        <For each={props.items ?? []}>{(x) => <Tooltip as="span" content={x} class={CHIP}>{x}</Tooltip>}</For>
      </span>
    </Show>
  );
}

function StandardPreview(props: { standard: NonNullable<Template["standard"]> }): JSX.Element {
  const slots = () => props.standard.slots ?? [];
  const choiceOf = (r: TemplateSlot) => {
    if (!r.choice) return "";
    const c = (props.standard.choices ?? []).find((x) => x.name === r.choice);
    const a = c?.alternates?.find((x) => x.name === r.alternate);
    return `${c ? entityLabel(c) : r.choice}: ${a ? entityLabel(a) : (r.alternate ?? "")}`;
  };
  return (
    <div class="flex flex-col gap-4" data-testid="preview-standard">
      <section class="flex flex-col gap-1.5">
        <Eyebrow label="Slots" hint="What a conforming system needs filled. Quorum is how many components the slot takes; accepts is the component types that may fill it (any, when empty), and a pinned slot is held to the products it names." />
        <div class="overflow-x-auto rounded-box border border-base-300">
          <table class="table table-sm">
            <thead>
              <tr><th>Slot</th><th class="whitespace-nowrap">Quorum</th><th>Accepts</th></tr>
            </thead>
            <tbody>
              <For each={slots()}>
                {(r) => (
                  <tr data-slot={r.name}>
                    <td>
                      <div class="flex flex-col">
                        <span>{entityLabel(r)}</span>
                        <Show when={r.label && r.label !== r.name}><span class="font-data text-xs text-faint sm:whitespace-nowrap">{r.name}</span></Show>
                        <Show when={choiceOf(r)}><span class="text-xs text-muted">{choiceOf(r)}</span></Show>
                      </div>
                    </td>
                    <td class="font-data tabular-nums sm:whitespace-nowrap">{quorumText(r)}</td>
                    <td>
                      <div class="flex flex-col gap-1">
                        <Chips items={r.accepted_types} none="any" />
                        <Show when={(r.pinned_products ?? []).length > 0}>
                          <span class="flex flex-wrap items-center gap-1 text-xs text-muted">
                            pinned to <Chips items={r.pinned_products} none="" />
                          </span>
                        </Show>
                      </div>
                    </td>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </div>
      </section>
      <Show when={(props.standard.choices ?? []).length > 0}>
        <section class="flex flex-col gap-1.5">
          <Eyebrow label="Choices" hint="A choice is answered one way by each conforming system: the slots of the alternate it takes are needed, the others are not. The first alternate is the template's default." />
          <ul class="flex flex-col gap-1.5 text-sm">
            <For each={props.standard.choices ?? []}>
              {(c) => (
                <li data-choice={c.name} class="flex flex-wrap items-center gap-1.5">
                  <span class="font-medium">{entityLabel(c)}</span>
                  <For each={c.alternates ?? []}>
                    {(a, i) => (
                      <span class={["badge badge-sm", { "badge-ghost": i() > 0, "badge-soft badge-info": i() === 0 }]}>
                        {entityLabel(a)}{i() === 0 ? " (default)" : ""}
                      </span>
                    )}
                  </For>
                </li>
              )}
            </For>
          </ul>
        </section>
      </Show>
      <Contract label="Declared properties" lines={props.standard.properties} />
      <Contract label="Declared metrics" lines={props.standard.metrics} />
    </div>
  );
}

function Contract(props: { label: string; lines?: NonNullable<Template["standard"]>["properties"] }): JSX.Element {
  return (
    <Show when={(props.lines ?? []).length > 0}>
      <section class="flex flex-col gap-1.5">
        <Eyebrow label={props.label} hint="The contract lines the standard declares: what every conforming system carries, with its default where the line sets one." />
        <ul class="flex flex-wrap gap-1.5">
          <For each={props.lines ?? []}>
            {(l) => (
              <li class={CHIP}>
                {l.name}
                <Show when={l.default !== undefined}>{` = ${valueText(l.default)}`}</Show>
                <Show when={l.required}>{" (required)"}</Show>
              </li>
            )}
          </For>
        </ul>
      </section>
    </Show>
  );
}

