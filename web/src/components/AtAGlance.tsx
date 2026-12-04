import { Show, type JSX } from "solid-js";
import TelemetryTab, { type TelemetryTabProps } from "./TelemetryTab";
import { createStarredKeys } from "../lib/driver_stars";

// AtAGlance (#3162) is a component's headline values: the keys the drivers its
// endpoints run star (#3069), each as its Telemetry row (value, last observed,
// stale and default markers, trend over the page's range, and the row menu),
// in star order. One self-contained section that takes an owner and its
// running drivers, so a page, a blade, a system's member list (#3163) or a
// dashboard widget (#1826) renders the same thing. Nothing starred that the
// owner holds, or no driver:read, and it renders nothing.
export type AtAGlanceProps = Omit<TelemetryTabProps, "glance" | "owner" | "glanceLabel" | "glanceRight"> & {
  // The card's eyebrow, "At a glance" unless a host names it (a member's name).
  label?: string;
  // The eyebrow's right end (a system's member card opens the member there).
  right?: JSX.Element;
};

export default function AtAGlance(props: AtAGlanceProps): JSX.Element {
  const starred = createStarredKeys(() => props.drivers);
  const keys = () => starred().map((s) => s.key);
  // Nothing starred mounts nothing: no list, so none of its reads.
  return (
    <Show when={keys().length > 0}>
      <TelemetryTab
        id={props.id}
        componentId={props.componentId}
        host={props.host}
        probes={props.probes}
        drivers={props.drivers}
        reporter={props.reporter}
        canRemove={props.canRemove}
        onRemove={props.onRemove}
        onTimeline={props.onTimeline}
        range={props.range}
        glance={keys()}
        glanceLabel={props.label}
        glanceRight={props.right}
        glanceFollow={props.glanceFollow}
      />
    </Show>
  );
}
