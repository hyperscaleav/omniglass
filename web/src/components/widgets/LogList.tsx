// The log list widget (#1832): a log binding's lines, newest first, live, with
// filters by severity and source.
import type { JSX } from "@solidjs/web";
import type { NoOptions } from "../../lib/widget_options";
import OccurrenceWidget from "./OccurrenceWidget";
import type { WidgetProps } from "./ViewWidget";

export default function LogList(props: WidgetProps<NoOptions>): JSX.Element {
  return <OccurrenceWidget primitive="log" binding={props.binding} hub={props.hub} />;
}
