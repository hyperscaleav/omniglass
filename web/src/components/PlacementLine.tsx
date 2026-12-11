import { Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import {
  effectivePlacementQuery, locationEffectivePlacementQuery, placementLine, useSourceLabel, type BindingOwner, type Placement,
} from "../lib/placement";

// useOwnerPlacement (#3514): who collects what is under a location or a
// component, read from the server (it walks the tree and knows what the caller
// may read). `own` is the binding on this owner itself, when it has one: the
// answer's candidates name every binding that reaches it.
export function useOwnerPlacement(kind: () => BindingOwner, id: () => string) {
  const location = useRead(locationEffectivePlacementQuery, () => kind() === "location" && ([id()] as const));
  const component = useRead(effectivePlacementQuery, () => kind() === "component" && ([id()] as const));
  const read = () => (kind() === "location" ? location : component);
  const placement = (): Placement | undefined => read().data?.placement;
  const own = createMemo(() => (read().data?.candidates ?? []).find((c) => c.owner_kind === kind() && c.owner_id === id()));
  const label = useSourceLabel(placement);
  const line = () => {
    const p = placement();
    if (!p) return undefined;
    const here = !!own() && p.source === kind() && (!p.source_id || p.source_id === id());
    return placementLine(p, label(), here ? kind() : undefined);
  };
  // Mid-sentence, the server is lower case: "Collected by the server (the default)".
  const phrase = () => line()?.replace(/^The server/, "the server");
  return { placement, own, line, phrase };
}

// PlacementLine: the one read-only line saying who collects and where that was
// set. With `heading` it carries its own "Collected by" heading (a location's
// Overview); without, the caller supplies the words around it.
export default function PlacementLine(props: { kind: BindingOwner; id: string; heading?: boolean; prefix?: boolean }): JSX.Element {
  const p = useOwnerPlacement(() => props.kind, () => props.id);
  const noun = () => (props.kind === "location" ? "this location and beneath it" : "this component");
  const text = () => {
    const l = p.line();
    if (!l) return undefined;
    return props.prefix ? `Collected by ${p.phrase()}` : l;
  };
  const body = (
    <Show when={text()} fallback={<span class="text-sm text-faint">Reading…</span>}>
      <span data-testid="placement-phrase" class="text-sm">{text()}</span>
    </Show>
  );
  return (
    <Show when={props.heading} fallback={body}>
      <section data-testid="placement-line" class="flex flex-col gap-1">
        <Eyebrow label="Collected by" hint={`Which outpost collects the endpoints on ${noun()}, and where that was set. A binding on a nearer location or on a component, and an endpoint's own pin, beat it. Nothing set means the server collects. It is changed on the Configure tab.`} />
        {body}
      </section>
    </Show>
  );
}
