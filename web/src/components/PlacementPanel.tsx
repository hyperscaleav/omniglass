import { For, Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { revalidated, useRead } from "../lib/read";
import { canFleet, useMe } from "../lib/auth";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import ListProblems from "./ListProblems";
import PlacementLine, { useOwnerPlacement } from "./PlacementLine";
import { outpostsQuery, SERVER_PIN } from "../lib/outposts";
import { endpointsQuery } from "../lib/endpoints";
import { effectivePlacementQuery, locationEffectivePlacementQuery, removeBinding, setBinding, type BindingOwner } from "../lib/placement";
import { bindSelectValue } from "../lib/selectvalue";
import { describeError } from "../lib/format";

// PlacementPanel (#3514): the Configure tab's outpost picker for a location or a
// component. It says who collects and where that was set, and lets an editor
// set, change or remove the binding on this owner. Everything below the owner
// uses the outpost unless a nearer owner or the endpoint's own pin says
// otherwise. A write that moves endpoints holding secrets needs secret:bind; the
// server's refusal shows here, where the action was taken.
export default function PlacementPanel(props: { kind: BindingOwner; id: string; canEdit: boolean }): JSX.Element {
  // The list takes a fleet-wide outpost:read (#4376).
  const me = useMe();
  const outposts = useRead(outpostsQuery, () => props.canEdit && canFleet(me.data, "outpost", "read") && ([] as const));
  const { own, loading } = useOwnerPlacement(() => props.kind, () => props.id);

  const [choice, setChoice] = createSignal("");
  const seeded = () => (own() ? (own()!.outpost ?? SERVER_PIN) : "");
  const picked = () => choice() || seeded();
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);

  async function run(act: () => Promise<unknown>) {
    setBusy(true);
    setErr(null);
    try {
      await act();
      setChoice("");
      await revalidated([effectivePlacementQuery.key, locationEffectivePlacementQuery.key, endpointsQuery.key]);
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setBusy(false);
    }
  }

  const noun = () => (props.kind === "location" ? "this location and beneath it" : "this component and the components beneath it");

  return (
    <section data-testid="placement-panel" class="flex flex-col gap-2 pb-3">
      <Eyebrow
        label="Collected by"
        hint={`Which outpost collects the endpoints on ${noun()}. A binding on a nearer location or on a component, and an endpoint's own pin, beat this one. Nothing set means the server collects.`}
      />
      <PlacementLine kind={props.kind} id={props.id} />
      <Show when={err()}>
        <div role="alert" data-testid="placement-error" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <Show when={props.canEdit}>
        <div class="flex flex-wrap items-center gap-2">
          <select
            // While a read is on its way, what it shows changes on its own, so
            // a touch then is no baseline to compare with (#4377).
            data-draft={outposts.isLoading || loading() ? "kept" : undefined}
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
          <Button intent="action" size="sm" disabled={busy() || !picked() || picked() === seeded()} onClick={() => void run(() => setBinding(props.kind, props.id, picked()))}>Set outpost</Button>
          <Show when={own()}>
            <Button intent="quiet" size="sm" disabled={busy()} onClick={() => void run(() => removeBinding(props.kind, props.id))}>Remove</Button>
          </Show>
        </div>
        <ListProblems reads={[["outposts", outposts, canFleet(me.data, "outpost", "read")]]} />
      </Show>
    </section>
  );
}
