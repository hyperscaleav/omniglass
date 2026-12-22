import type { JSX } from "@solidjs/web";
import { useSeverity } from "../lib/severity";
import Tooltip from "./ui/Tooltip";

// SeverityBadge is the console's one severity chip (#917). It takes a level NAME
// as it rides an alarm and renders the catalog's label in the catalog's color,
// with a hint that teaches what the level declares it does to its component
// (none, degrade it, or take it out). An unknown name, or any name while the
// levels are still loading, renders as itself in the neutral chip. `even` makes
// every level's chip as wide as the catalog's longest label needs, for a column
// of them.

// evenWidth is that width, for the head of such a column. In em, so it follows
// the chip's own text size: about 0.56em a letter, and the room at each end.
// Never narrower than the shipped scale's.
export function evenWidth(scale: ReturnType<ReturnType<typeof useSeverity>>): string {
  const longest = scale.levels.reduce((n, l) => Math.max(n, scale.look(l.name).label.length), 0);
  return `${Math.max(5.2, 0.7 + 0.56 * longest).toFixed(2)}em`;
}

export default function SeverityBadge(props: { name: string; size?: "xs" | "sm"; even?: boolean; class?: string }): JSX.Element {
  const scale = useSeverity();
  const look = () => scale().look(props.name);
  const width = () => (props.even ? evenWidth(scale()) : undefined);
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
      class={`badge badge-${props.size ?? "sm"} shrink-0 ${props.even ? "px-0" : ""} ${look().badge} ${props.class ?? ""}`}
      style={width() ? { width: width() } : undefined}
      data-severity={props.name}
      content={hint()}
    >
      {look().label}
    </Tooltip>
  );
}
