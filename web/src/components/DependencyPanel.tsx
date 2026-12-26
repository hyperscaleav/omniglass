import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Drawer from "./Drawer";
import InfoTip from "./InfoTip";
import { ArrowUpRight, X } from "./icons";
import { withBase } from "../lib/base";
import { useFormActions } from "../lib/formactions";
import { portDown } from "../lib/dependencies";
import { joinedWords } from "../lib/joined";
import { relationshipsHref } from "../lib/relationships";
import { Status } from "./RelationshipTree";
import type { ShownRow } from "../lib/relationship_tree";

// The side panel of a dependency (#2428, #4036): how the two are joined, what the switch
// says of the port, how the other one is, and Remove for someone who may. What each of
// those means is on its (i). A dependency is a fact of the component that relies on the other, so
// only that one's page removes it.
export default function DependencyPanel(props: { row: ShownRow; icon: JSX.Element; holding: boolean; onRemove?: () => void; busy: boolean; now: number; closing: boolean; onClose: () => void }): JSX.Element {
  const r = () => props.row;
  const edge = () => r().edge!;
  // The one whose port it is: the other when this page relies on it.
  const at = () => (r().relies ? r().label : "This component");
  const Fact = (p: { name: string; hint?: string; children: JSX.Element }): JSX.Element => (
    <><dt class="flex items-center gap-1 self-start text-faint">{p.name}<Show when={p.hint}>{(h) => <InfoTip text={h()} label={p.name} />}</Show></dt><dd class="flex min-w-0 flex-wrap items-center gap-2">{p.children}</dd></>
  );
  // A state that is wrong, in the words its row wears, with what it means beside it.
  const Mark = (p: { word: string; class: string; hint: string }): JSX.Element => (
    <span class="inline-flex items-center gap-1 text-faint"><span class={`badge badge-sm ${p.class}`}>{p.word}</span><InfoTip text={p.hint} label={p.word} /></span>
  );
  return (
    <Drawer
      open={!props.closing}
      onClose={props.onClose}
      title={<span class="flex min-w-0 items-center gap-2">{props.icon}<span class="truncate">{r().label}</span></span>}
      headerExtra={
        <a class="link link-hover inline-flex items-center gap-1 text-sm" href={withBase(relationshipsHref("component", r().other!.id))} aria-label={`Open ${r().label}`} data-testid="related-open-page">
          Open page
          <ArrowUpRight size={14} />
        </a>
      }
    >
      <div data-testid="dependency-panel" class="flex flex-col gap-4 text-sm">
        <Show when={props.onRemove}><Rail busy={props.busy} label={r().label} onRemove={() => props.onRemove!()} /></Show>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 text-xs">
          <Fact name="Relationship" hint={r().hint}>{joinedWords(r())}</Fact>
          <Show when={portDown(edge())}>
            <Fact name="Port">{edge().port}<Mark word="port down" class="badge-soft badge-error" hint={`${at()} reports it down: no link, and no PoE through it. Whatever is plugged into it is dark until the port comes back.`} /></Fact>
          </Show>
          <Show when={!!edge().port && edge().port_state === "unknown"}>
            <Fact name="Port">{edge().port}<Mark word="no link reported" class="badge-ghost" hint={`${at()} has not read its ports yet, or names them another way. Check the spelling against its Ports list, or a port going down here will explain nothing.`} /></Fact>
          </Show>
          <Show when={r().where}><Fact name="Location">{r().where}</Fact></Show>
          <Show when={r().health || props.holding}>
            <Fact name="Status">
              <Status row={r()} now={props.now} />
              <Show when={props.holding}><Mark word="holding this" class="badge-soft badge-error" hint="It does not answer, so this component's endpoints wait until it does." /></Show>
            </Fact>
          </Show>
        </dl>
      </div>
    </Drawer>
  );
}

// It draws nothing: it tells the Drawer what its button does.
function Rail(props: { busy: boolean; label: string; onRemove: () => void }): JSX.Element {
  useFormActions().bind({
    busy: () => props.busy,
    destructives: () => [{ label: "Remove", ariaLabel: `Remove ${props.label}`, icon: X, onClick: () => props.onRemove() }],
  });
  return null;
}
