import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import TelemetryTab, { type TelemetryTabProps } from "./TelemetryTab";
import type { Glance } from "../lib/glance";

// AtAGlance (#3162, #3069) is an owner's headline values: the values whose
// driver stars their key, as the owner's glance view answers them, each as
// its Telemetry row (value, last observed, stale and default markers, trend
// over the page's range, and the row menu), in the view's order. One
// self-contained section that takes the glance its host read, so a page, a
// blade, a system's card (its own or a member's) or a dashboard widget (#1826)
// renders the same thing. A glance with nothing starred renders nothing.
export type AtAGlanceProps = Omit<TelemetryTabProps, "glance" | "glanceLabel" | "glanceRight" | "glanceUntitled" | "drivers" | "probes"> & {
  glance: Glance | undefined;
  // The card's eyebrow, "At a glance" unless a host names it (a member's name).
  label?: string;
  // The eyebrow's right end (a system's member card opens the member there).
  right?: JSX.Element;
  // No eyebrow: a system's own card sits straight under its section's heading,
  // so it takes no second title (#4050).
  untitled?: boolean;
};

export default function AtAGlance(props: AtAGlanceProps): JSX.Element {
  return (
    <Show when={props.glance && props.glance.keys.length > 0 ? props.glance : undefined}>
      {(g) => (
        <TelemetryTab
          owner={props.owner}
          id={props.id}
          componentId={props.componentId}
          host={props.host}
          probes={[]}
          drivers={[]}
          reporter={props.reporter}
          canRemove={props.canRemove}
          onRemove={props.onRemove}
          onTimeline={props.onTimeline}
          range={props.range}
          glance={g()}
          glanceLabel={props.label}
          glanceRight={props.right}
          glanceUntitled={props.untitled}
          glanceFollow={props.glanceFollow}
        />
      )}
    </Show>
  );
}
