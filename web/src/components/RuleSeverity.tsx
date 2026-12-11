import type { JSX } from "@solidjs/web";
import SeverityBadge from "./SeverityBadge";
import Tooltip from "./ui/Tooltip";

// RuleSeverity is a rule's severity as every rule surface shows it, either
// tier (#3329, one model): the level's badge, or the neutral informational
// chip for a rule that writes its events and opens no alarm.
export default function RuleSeverity(p: { severity?: string }): JSX.Element {
  return p.severity
    ? <SeverityBadge name={p.severity} />
    : <Tooltip as="span" tabIndex={0} class="badge badge-ghost badge-sm shrink-0" content="Records its events and opens no alarm">informational</Tooltip>;
}
