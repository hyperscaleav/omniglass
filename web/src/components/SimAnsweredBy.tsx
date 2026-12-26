import { Show } from "solid-js";
import { answeredByName } from "../lib/simulation";

// SimAnsweredBy names the component whose simulation answers for another: its
// label, and its name beside it, since many components share a label.
export default function SimAnsweredBy(props: { sim: { served_by?: string; served_by_label?: string } }) {
  return (
    <span data-testid="sim-answered-by">
      <span class="font-medium">{answeredByName(props.sim)}</span>
      <Show when={props.sim.served_by_label && props.sim.served_by_label !== props.sim.served_by}>
        {" "}<span class="font-data text-xs text-muted">{props.sim.served_by}</span>
      </Show>
    </span>
  );
}
