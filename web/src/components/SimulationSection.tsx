import { Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "@solidjs/router";
import { useQuery } from "@tanstack/solid-query";
import Eyebrow from "./Eyebrow";
import Button from "./Button";
import SimComponentDrawer from "./SimComponentDrawer";
import SimStatusBadge from "./SimStatusBadge";
import { FlaskConical } from "./icons";
import { can, useMe } from "../lib/auth";
import { useShowcase } from "../lib/authStatus";
import { fmtCount, rel } from "../lib/format";
import { componentSimKey, getComponentSim, componentSimPollMs } from "../lib/simulation";

// SimulationSection: a component's own page says when the component is a
// simulated component (#890), with where it is served, what has reached it and
// what is broken, and opens the same drawer the Simulation page does. A
// component that is not simulated, or a reader who cannot read simulation,
// or a showcase (#3225), renders nothing at all.
export default function SimulationSection(props: { componentId: string }): JSX.Element {
  const me = useMe();
  // A showcase (#3225) hides the whole card, its Open simulation action with
  // it: the card is the simulator's own facts, which a real install has none of.
  const showcase = useShowcase();
  const sim = useQuery(() => ({
    queryKey: componentSimKey(props.componentId),
    queryFn: () => getComponentSim(props.componentId),
    enabled: can(me.data, "simulation", "read") && !showcase(),
    refetchInterval: (q) => componentSimPollMs(q.state.data),
    retry: false,
  }));
  const [open, setOpen] = createSignal(false);
  const navigate = useNavigate();
  return (
    <Show when={!showcase() && sim.data?.simulated ? sim.data : undefined}>
      {(s) => (
        <section data-testid="leaf-simulation" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
          <Eyebrow
            label="Simulation"
            hint="A simulator beside the outpost answers for this component: a loopback address speaking its product's protocols, so collection reads it as real hardware. Impair it to watch monitoring notice."
            right={<Button size="xs" icon={FlaskConical} onClick={() => setOpen(true)}>Open simulation</Button>}
          />
          {/* Rows align on their first baseline (#1379): a monospace
              outpost, address or hit count beside the card's text label. */}
          <dl class="mt-2 grid grid-cols-[6rem_1fr] items-baseline gap-x-3 gap-y-1">
            <dt class="text-faint">Outpost</dt>
            <dd class="font-data text-xs">{s().outpost}</dd>
            <Show when={s().served_by}>
              <dt class="text-faint">Served by</dt>
              <dd class="text-xs">The simulated component <span class="font-data">{s().served_by}</span> answers at this address; this component is not a simulation of its own.</dd>
            </Show>
            <dt class="text-faint">Address</dt>
            <dd class="font-data text-xs">{s().address}</dd>
            <dt class="text-faint">Status</dt>
            <dd>
              <Show when={s().activity} fallback={<span class="text-xs text-faint">not reported</span>}>
                {(a) => <SimStatusBadge sim={a()} />}
              </Show>
            </dd>
            <dt class="text-faint">Hits</dt>
            <dd class="font-data text-xs tnum">
              {fmtCount(s().activity?.hits ?? 0)}
              <Show when={s().activity?.last_hit_at}>
                <span class="ml-2 text-faint">last {rel(s().activity!.last_hit_at!)}{s().activity?.last_protocol ? ` via ${s().activity!.last_protocol}` : ""}</span>
              </Show>
            </dd>
          </dl>
          <SimComponentDrawer id={open() ? (s().served_by_id ?? props.componentId) : null} onClose={() => setOpen(false)} onRemoved={() => navigate("/simulation")} showOpen={false} />
        </section>
      )}
    </Show>
  );
}
