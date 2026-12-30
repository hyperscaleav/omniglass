// The event list widget (#1832): an event binding's occurrences, newest first,
// live, with a filter by key.
import type { JSX } from "@solidjs/web";
import type { NoOptions } from "../../lib/widget_options";
import OccurrenceWidget from "./OccurrenceWidget";
import type { WidgetProps } from "./ViewWidget";

export default function EventList(props: WidgetProps<NoOptions>): JSX.Element {
  return <OccurrenceWidget primitive="event" binding={props.binding} hub={props.hub} />;
}
