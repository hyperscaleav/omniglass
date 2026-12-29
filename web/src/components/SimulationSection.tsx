import { Show, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { useNavigate } from "../lib/base";
import Eyebrow from "./Eyebrow";
import Button from "./Button";
import SimComponentDrawer from "./SimComponentDrawer";
import SimAnsweredBy from "./SimAnsweredBy";
import SimStatusBadge from "./SimStatusBadge";
import { FlaskConical } from "./icons";
import { can, useMe } from "../lib/auth";
import { useShowcase } from "../lib/authStatus";
import { fmtCount, rel } from "../lib/format";
import { useRead } from "../lib/read";
import { componentSimQuery, componentSimPollMs } from "../lib/simulation";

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
  const sim = useRead(componentSimQuery, () => can(me.data, "simulation", "read") && !showcase() && ([props.componentId] as const), {
    refetchInterval: (data) => componentSimPollMs(data),
    retry: false,
  });
  const [open, setOpen] = createSignal(false);
  const navigate = useNavigate();
  // Another component answers and the reader cannot see its simulation: they are
  // told which one, and there is nothing of it to show or open (#4077).
  const hidden = () => !!sim.data?.served_by && !sim.data.served_by_id;
  return (
    <Show when={!showcase() && sim.data?.simulated ? sim.data : undefined}>
      {(s) => (
        <section data-testid="leaf-simulation" class="rounded-box border border-base-300 bg-base-100 p-3.5 text-sm">
          <Eyebrow
            label="Simulation"
            hint="A simulator beside the outpost answers for this component: a loopback address speaking its product's protocols, so collection reads it as real hardware. Impair it to watch monitoring notice."
            right={<Show when={!hidden()}><Button reads size="xs" icon={FlaskConical} onClick={() => setOpen(true)}>Open simulation</Button></Show>}
          />
          {/* Rows align on their first baseline (#1379): a monospace
              outpost, address or hit count beside the card's text label. */}
          <dl class="mt-2 grid grid-cols-[6rem_1fr] items-baseline gap-x-3 gap-y-1">
            <dt class="text-faint">Outpost</dt>
            <dd class="font-data text-xs">{s().outpost}</dd>
            <Show when={s().served_by}>
              <dt class="text-faint">Served by</dt>
              <dd class="text-xs">The simulated component <SimAnsweredBy sim={s()} /> answers at this address; this component is not a simulation of its own.</dd>
            </Show>
            <dt class="text-faint">Address</dt>
            <dd class="font-data text-xs">{s().address}</dd>
            <Show when={!hidden()}>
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
            </Show>
          </dl>
          <SimComponentDrawer id={open() ? (s().served_by_id ?? props.componentId) : null} onClose={() => setOpen(false)} onRemoved={() => navigate("/simulation")} showOpen={false} />
        </section>
      )}
    </Show>
  );
}
