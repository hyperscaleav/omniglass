import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { outpostsQuery, SERVER_PIN } from "../lib/outposts";
import { locationsQuery } from "../lib/locations";
import { endpointsQuery } from "../lib/endpoints";
import {
  collectorPhrase, effectivePlacementQuery, outpostBindingsQuery, placementPhrase, removeBinding, resolveLocationPlacement,
  setBinding, type BindingOwner, type Placement,
} from "../lib/placement";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";

// PlacementPanel (#3514): which outpost collects the endpoints under a location
// or a component. It says who collects and where that was set, and lets an
// editor set, change or remove the binding on this owner. Everything below
// the owner uses the outpost unless a nearer owner or the endpoint's own pin says
// otherwise, so the line also names what the owner takes from above.
export default function PlacementPanel(props: { kind: BindingOwner; id: string; canEdit: boolean }): JSX.Element {
  const outposts = useRead(outpostsQuery);
  const bindings = useRead(outpostBindingsQuery, () => props.kind === "location" && ([] as const));
  const locations = useRead(locationsQuery, () => props.kind === "location" && ([] as const));
  // A component's answer comes from the server, which also knows its location
  // tree and component tree; a location's is worked out here from the bindings
  // the caller can read, the same walk up the tree.
  const effective = useRead(effectivePlacementQuery, () => props.kind === "component" && ([props.id] as const));

  // The binding on this owner itself. A component's comes with its answer (the
  // winner and what it shadows); a location's is in the bindings list.
  const own = createMemo(() => {
    if (props.kind === "location") return (bindings.data ?? []).find((b) => b.owner_kind === "location" && b.owner_id === props.id);
    const c = (effective.data?.candidates ?? []).find((x) => x.owner_kind === "component" && x.owner_id === props.id);
    return c ? { outpost: c.outpost } : undefined;
  });
  const placement = createMemo<Placement | undefined>(() => {
    if (props.kind === "component") return effective.data?.placement;
    if (!bindings.data || !locations.data) return undefined;
    return resolveLocationPlacement(props.id, locations.data, bindings.data);
  });
  const hereSource = () => {
    const p = placement();
    return !!p && p.source === props.kind && !!own() && (p.source_id ? p.source_id === props.id : true);
  };
  const phrase = () => {
    const p = placement();
    if (!p) return "";
    if (hereSource()) return `Collected by ${collectorPhrase(p)}, set ${props.kind === "location" ? "at this location" : "on this component"}`;
    return `Collected by ${placementPhrase(p)}`;
  };

  const [choice, setChoice] = createSignal("");
  const seeded = () => (own() ? (own()!.outpost ?? SERVER_PIN) : "");
  const picked = () => choice() || seeded();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  async function refresh() {
    await revalidated([outpostBindingsQuery.key, effectivePlacementQuery.key, endpointsQuery.key]);
  }
  async function save() {
    if (!picked()) return;
    setBusy(true);
    setErr(null);
    try {
      await setBinding(props.kind, props.id, picked());
      setChoice("");
      await refresh();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }
  async function remove() {
    setBusy(true);
    setErr(null);
    try {
      await removeBinding(props.kind, props.id);
      setChoice("");
      await refresh();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const noun = () => (props.kind === "location" ? "this location and beneath it" : "this component and the components beneath it");
  const id = `placement-${props.kind}`;

  return (
    <section data-testid="placement-panel" class="flex flex-col gap-2">
      <Eyebrow
        label="Collected by"
        hint={`Which outpost collects the endpoints on ${noun()}. A binding on a nearer location or on a component, and an endpoint's own pin, beat this one. Nothing set means the server collects.`}
      />
      <Show when={placement()} fallback={<span class="text-sm text-faint">Reading…</span>}>
        <span data-testid="placement-phrase" class="text-sm">{phrase()}</span>
      </Show>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <Show when={props.canEdit}>
        <div class="flex flex-wrap items-center gap-2">
          <select
            id={id}
            aria-label="Outpost"
            class="select select-bordered select-sm min-w-0 flex-1"
            ref={bindSelectValue(picked, () => outposts.data)}
            disabled={busy()}
            onChange={(e) => setChoice(e.currentTarget.value)}
          >
            <option value="" disabled>Choose an outpost</option>
            <option value={SERVER_PIN}>The server</option>
            <For each={outposts.data ?? []}>{(o) => <option value={o.name}>{o.name}</option>}</For>
          </select>
          <Button intent="action" size="sm" disabled={busy() || !picked() || picked() === seeded()} onClick={() => void save()}>Set outpost</Button>
          <Show when={own()}>
            <Button intent="quiet" size="sm" disabled={busy()} onClick={() => void remove()}>Remove</Button>
          </Show>
        </div>
      </Show>
    </section>
  );
}
