import { Show, createMemo } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import Eyebrow from "./Eyebrow";
import CascadeSource from "./CascadeSource";
import ListProblems from "./ListProblems";
import {
  collectorPhrase, effectivePlacementQuery, locationEffectivePlacementQuery, placementSource, type BindingOwner, type Placement,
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
  const loading = () => read().isLoading;
  const own = createMemo(() => (read().data?.candidates ?? []).find((c) => c.owner_kind === kind() && c.owner_id === id()));
  // The name alone; where it was set is its tip.
  const name = () => {
    const p = placement();
    return p ? collectorPhrase(p).replace(/^the server/, "The server") : undefined;
  };
  const source = () => {
    const p = placement();
    if (!p) return undefined;
    const here = !!own() && p.source === kind() && (!p.source_id || p.source_id === id());
    return placementSource(p, here ? kind() : undefined);
  };
  return { read, placement, own, name, source, loading };
}

// PlacementLine: the one read-only line saying who collects, with where that
// was set as its tooltip. With `heading` it carries its own "Collected by"
// heading (a location's Overview).
export default function PlacementLine(props: { kind: BindingOwner; id: string; heading?: boolean }): JSX.Element {
  const p = useOwnerPlacement(() => props.kind, () => props.id);
  const noun = () => (props.kind === "location" ? "this location and beneath it" : "this component");
  const body = (
    <Show when={p.name()} fallback={
      <Show when={p.read().error} fallback={<span class="text-sm text-faint">Reading…</span>}>
        <ListProblems reads={[["who collects", p.read()]]} />
      </Show>
    }>
      <CascadeSource source={p.source()} class="text-sm" data-testid="placement-phrase">{p.name()}</CascadeSource>
    </Show>
  );
  return (
    <Show when={props.heading} fallback={body}>
      <section data-testid="placement-line" class="flex flex-col gap-1">
        <Eyebrow label="Collected by" hint={`Which outpost collects the endpoints on ${noun()}, Hover it to see where that was set. A binding on a nearer location or on a component, and an endpoint's own pin, beat it. Nothing set means the server collects. It is changed on the Configure tab.`} />
        {body}
      </section>
    </Show>
  );
}
