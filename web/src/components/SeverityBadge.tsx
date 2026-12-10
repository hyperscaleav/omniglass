import type { JSX } from "@solidjs/web";
import { useSeverity } from "../lib/severity";
import Tooltip from "./ui/Tooltip";

// SeverityBadge is the console's one severity chip (#917). It takes a level NAME
// as it rides an alarm and renders the catalog's label in the catalog's color,
// with a hint that teaches what the level declares it does to its component
// (none, degrade it, or take it out). An unknown name, or any name while the
// levels are still loading, renders as itself in the neutral chip.
export default function SeverityBadge(props: { name: string; size?: "xs" | "sm"; class?: string }): JSX.Element {
  const scale = useSeverity();
  const look = () => scale().look(props.name);
  const hint = () =>
    !look().known
      ? undefined
      : look().effect === "outage"
        ? `${look().label}: an active alarm at this level puts its component in outage`
        : look().effect === "none"
          ? `${look().label}: an active alarm at this level does not affect its component's health`
          : `${look().label}: an active alarm at this level degrades its component`;
  return (
    <Tooltip as="span" tabIndex={0}
      class={`badge badge-${props.size ?? "sm"} shrink-0 ${look().badge} ${props.class ?? ""}`}
      data-severity={props.name}
      content={hint()}
    >
      {look().label}
    </Tooltip>
  );
}
