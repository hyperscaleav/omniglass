import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";

// A browser breaks a line at a hyphen, which would cut a serial number in two.
// A longer value than this may break, since it would not fit its column.
const WHOLE_MAX = 32;

// MatchedOn is a "Matched on" cell (#3889): the field a driver's match looked up
// and its value, such as "Serial number SN4", with any other facts on lines of
// their own under it.
export default function MatchedOn(props: { on: { field: string; value: string }; class?: string; children?: JSX.Element }): JSX.Element {
  return (
    <div class={props.class ?? "flex min-w-0 flex-col"} data-testid="matched-on">
      <Show when={props.on.field}>
        <span>
          {props.on.field}
          <Show when={props.on.value}>
            {(v) => <>{" "}<span class={["font-data", v().length <= WHOLE_MAX ? "whitespace-nowrap" : "break-all"]}>{v()}</span></>}
          </Show>
        </span>
      </Show>
      {props.children}
    </div>
  );
}
