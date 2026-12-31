import { createMemo } from "solid-js";
import Picker, { PICKER_CLASS } from "./ui/Picker";
import type { Listed } from "./ListProblems";
import { readsOptions, readsValue, type ReadsSources } from "../lib/rule_form";

export type KeyLane = "metric" | "property";

// KeyPicker: find one metric or property by typing its label, name or unit
// (#3914). The one field a rule form chooses a catalog key with: the event
// rule's Reads and the calc rule's inputs and output. The list is readsOptions'
// (grouped by kind, a watched component's own keys first). A form that stores
// the key alone passes no lane, and the catalogs say which one it is in.
export default function KeyPicker(props: ReadsSources & {
  sampleKey: string;
  lane?: KeyLane;
  onChange: (key: string, lane: KeyLane) => void;
  invalid?: boolean;
  "aria-label"?: string;
  read?: readonly Listed[];
}) {
  const lane = (): KeyLane => props.lane ?? (props.metrics.some((m) => m.name === props.sampleKey) ? "metric" : "property");
  // Memoized: the picker reads its options many times, and they are a sort of
  // both catalogs.
  const options = createMemo(() => readsOptions({ metrics: props.metrics, properties: props.properties, onComponent: props.onComponent }));
  return (
    <Picker
      options={options()}
      read={props.read}
      value={props.sampleKey ? readsValue(lane(), props.sampleKey) : null}
      onChange={(v) => {
        if (!v) return;
        const sep = v.indexOf(":");
        props.onChange(v.slice(sep + 1), v.slice(0, sep) as KeyLane);
      }}
      placeholder="Type to find a metric or property…"
      aria-label={props["aria-label"]}
      aria-required="true"
      class={`${PICKER_CLASS}${props.invalid ? " input-error" : ""}`}
    />
  );
}
