import type { JSX } from "@solidjs/web";
import { Box, Boxes } from "./icons";

// SubjectIcon (#3745) is the one mark for what an alarm, a list row or a header
// is about: a single box for a component, three boxes for a
// system. Each has its own color too, but the shape works alone for people who
// cannot tell the colors apart. Draw it here, never inline.
// color="inherit" takes the color from the parent instead, for a place where the
// color says something else (the map tints a marker by health).
export type SubjectKind = "system" | "component";

const LABEL: Record<SubjectKind, string> = { system: "System", component: "Component" };

export default function SubjectIcon(props: { kind: SubjectKind; size?: number; color?: "inherit" }): JSX.Element {
  return (
    <span role="img" aria-label={LABEL[props.kind]} data-subject={props.kind} class="inline-flex shrink-0" style={props.color === "inherit" ? undefined : { color: `var(--og-subject-${props.kind})` }}>
      {props.kind === "system" ? <Boxes size={props.size ?? 14} /> : <Box size={props.size ?? 14} />}
    </span>
  );
}
