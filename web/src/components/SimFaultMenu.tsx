import { mayHaveLanded, NO_ANSWER } from "../api/client";
import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useRead } from "../lib/read";
import Popover from "./ui/Popover";
import { Zap } from "./icons";
import { describeError } from "../lib/format";
import { pushToast } from "../lib/toast";
import { FAULT_GROUPS, FAULT_GROUP_LABEL, applyFaultSteps, faultActions, type FaultAction, type HeldFault } from "../lib/simfaults";
import { componentSimQuery, mayChangeSim, toImpairment, type SimComponent, type SimSurface } from "../lib/simulation";
import Tooltip from "./ui/Tooltip";

// SimFaultMenu: the named ways to break a simulated component, and Restore (#2462),
// generated from what its profile can do (lib/simfaults). One button opens the
// menu; choosing an action runs it, with no JSON typed. It renders nothing for
// a caller who may not change this component's simulation (the row's own
// actions, #4076): a viewer sees faults and cannot set them.
//
// The surface (which routes can be fired) is read when the menu opens, so 200
// rows on the Simulation page do not each read it; a host that already holds it
// (the drawer) passes it in. Pinned values and per-protocol refusal (#909) are
// the "pinned" group, empty until they land.
export default function SimFaultMenu(props: {
  componentId: string;
  sim: Pick<SimComponent, "impairment" | "faults" | "actions"> | undefined;
  name?: string;
  surfaces?: readonly SimSurface[];
  // "button" (the default) is the labelled menu button; "inline" lays every
  // action out as buttons, for the drawer.
  layout?: "button" | "inline";
}): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [busy, setBusy] = createSignal<string | null>(null);
  const allowed = () => mayChangeSim(props.sim);
  const inline = () => props.layout === "inline";
  // Read the surface only when it is wanted and not already held.
  const read = useRead(componentSimQuery, () => allowed() && !props.surfaces && (open() || inline()) && ([props.componentId] as const), { staleTime: 30_000, retry: false });
  const surfaces = () => props.surfaces ?? read.data?.surface ?? [];
  const held = (): HeldFault[] => (props.sim?.faults ?? []).map((f) => ({ path: f.path, value: f.value, default: f.default, since: f.since }));
  const actions = createMemo(() => faultActions(surfaces(), { impairment: toImpairment(props.sim?.impairment), faults: held() }));
  const grouped = createMemo(() =>
    FAULT_GROUPS.map((g) => ({ group: g, items: actions().filter((a) => a.group === g) })).filter((g) => g.items.length > 0),
  );

  async function run(a: FaultAction) {
    setOpen(false);
    setBusy(a.id);
    try {
      await applyFaultSteps(props.componentId, a.steps);
    } catch (e) {
      pushToast({ tone: "error", title: mayHaveLanded(e) ? NO_ANSWER : `${a.label} failed`, body: () => <>{describeError(e)}</> });
    } finally {
      setBusy(null);
    }
  }

  const item = (a: () => FaultAction) => (
    <Tooltip
      through
      type="button"
      class={[inline() ? "btn btn-quiet btn-sm" : "w-full px-2 py-1.5 text-left text-[12px]", { "btn-danger": inline() && a().group === "restore" }]}
      content={a().hint}
      disabled={busy() !== null}
      data-testid="sim-fault-action"
      data-action={a().id}
      onClick={() => void run(a())}
    >
      {a().label}
    </Tooltip>
  );

  return (
    <Show when={allowed()}>
      <Show
        when={!inline()}
        fallback={
          <div class="flex flex-col gap-2.5" data-testid="sim-fault-actions">
            <Show when={!props.surfaces && read.isPending}>
              <div class="skeleton h-8 w-full" aria-busy="true" />
            </Show>
            <For each={grouped()} keyed={(g) => g.group}>
              {(g) => (
                <div class="flex flex-wrap items-center gap-1.5" data-group={g().group}>
                  <span class="eyebrow w-24 flex-none">{FAULT_GROUP_LABEL[g().group]}</span>
                  <For each={g().items} keyed={(a) => a.id}>{item}</For>
                </div>
              )}
            </For>
          </div>
        }
      >
        <Popover class="btn btn-quiet btn-xs gap-1.5"
          placement="bottom-end"
          open={open()}
          onOpenChange={setOpen}
          aria-label={`Break ${props.name ?? "this component"}`}
          title="Break this component on purpose, or restore it"
          contentClass="menu z-50 w-48 rounded-box border border-base-300 bg-base-100 p-1.5 shadow-2xl focus:outline-none"
          contentLabel="Break or restore"
          data-testid="sim-fault-menu"
          content={
            <>
              <Show when={!props.surfaces && read.isPending}>
                <div class="skeleton m-1 h-16" aria-busy="true" />
              </Show>
              <For each={grouped()} keyed={(g) => g.group}>
                {(g) => (
                  <>
                    <p class="menu-title px-2 pb-1 pt-1.5 text-[10.5px]">{FAULT_GROUP_LABEL[g().group]}</p>
                    <ul class="flex flex-col">
                      <For each={g().items} keyed={(a) => a.id}>{(a) => <li>{item(a)}</li>}</For>
                    </ul>
                  </>
                )}
              </For>
            </>
          }
        >
          <Zap size={13} />
          Break
        </Popover>
      </Show>
    </Show>
  );
}
