import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Drawer from "./Drawer";
import { ArrowUpRight, X } from "./icons";
import { withBase } from "../lib/base";
import { useFormActions } from "../lib/formactions";
import { portDown } from "../lib/dependencies";
import { joinedWords } from "../lib/joined";
import { relationshipsHref } from "../lib/relationships";
import { Status } from "./RelationshipTree";
import type { ShownRow } from "../lib/relationship_tree";

// The side panel of a dependency (#2428, #4036): how the two are joined and what that
// means when one of them goes down, what the switch says of the port, and Remove for
// someone who may. A dependency is a fact of the component that relies on the other, so
// only that one's page removes it.
export default function DependencyPanel(props: { row: ShownRow; icon: JSX.Element; holding: boolean; onRemove?: () => void; busy: boolean; now: number; closing: boolean; onClose: () => void }): JSX.Element {
  const r = () => props.row;
  const edge = () => r().edge!;
  // The one whose port it is: the other when this page relies on it.
  const at = () => (r().relies ? r().label : "This component");
  const Fact = (p: { name: string; children: JSX.Element }): JSX.Element => <><dt class="text-faint">{p.name}</dt><dd class="min-w-0">{p.children}</dd></>;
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
          <Fact name="Relationship">{joinedWords(r())}</Fact>
          <Show when={r().where}><Fact name="Location">{r().where}</Fact></Show>
          <Show when={r().health}><Fact name="Status"><Status row={r()} now={props.now} /></Fact></Show>
        </dl>
        <p class="text-base-content/80">{r().hint}</p>
        <Show when={props.holding}><p class="text-error">It does not answer, so this component's endpoints wait until it does.</p></Show>
        <Show when={portDown(edge())}>
          <p class="text-error">{at()} reports port {edge().port} down: no link, and no PoE through it. Whatever is plugged into it is dark until the port comes back.</p>
        </Show>
        <Show when={!!edge().port && edge().port_state === "unknown"}>
          <p class="text-muted">
            {at()} reports no link for a port named {edge().port}: it has not read its port table yet, or names its ports otherwise. Check the spelling against the port names its port table reads, or a port going down here will explain nothing.
          </p>
        </Show>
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
