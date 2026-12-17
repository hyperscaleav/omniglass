import type { JSX } from "@solidjs/web";
import { Check } from "./icons";
import Tooltip from "./ui/Tooltip";
import { fmtTime } from "../lib/format";

// AcknowledgedMark is the green check of an alarm somebody has seen (#3671):
// who and when on hover, and as its name.
export default function AcknowledgedMark(props: { by?: string; at?: string | null; class?: string }): JSX.Element {
  const words = () => `Acknowledged${props.by ? ` by ${props.by}` : ""}`;
  return (
    <Tooltip through as="span" tabIndex={0} role="img" aria-label={words()} data-testid="alarm-acknowledged" class={`inline-flex text-success ${props.class ?? ""}`} content={`${words()}${props.at ? `, ${fmtTime(props.at)}` : ""}`}>
      <Check size={14} />
    </Tooltip>
  );
}
