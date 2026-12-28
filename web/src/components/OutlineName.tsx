import Tooltip from "./ui/Tooltip";

// One name renderer for every outline row (#2438): a location, a system header,
// a system in the matches and a component all set their name here, in the one
// face. The data font is for numbers and identifiers; a name is a name, so a
// row's kind changes its weight and tone and never its font.
export type NameKind = "location" | "system" | "group" | "component" | "address" | "plain";

export const NAME_CLASS: Record<NameKind, string> = {
  location: "font-semibold",
  system: "font-semibold",
  group: "text-[13px] font-medium text-muted",
  component: "",
  // A location read as the address of the system it wears (#2757): its name
  // leads the row and the address follows, muted.
  address: "text-muted",
  // A place the reader may not open (ADR-3888): its name, and nothing to press.
  plain: "text-muted",
};

// The system a component listed where it is placed belongs to (#4115): words and
// never a link, since the reader may hold nothing but the system's name.
export function InSystems(props: { labels: string[] }) {
  const words = () => `in ${props.labels.length > 1 ? "systems" : "system"} ${props.labels.join(", ")}`;
  return (
    <Tooltip as="span" data-in-system content={words()} class="min-w-0 shrink-[999] truncate rounded border border-base-content/15 px-1.5 text-[11px] leading-4 text-muted">
      {words()}
    </Tooltip>
  );
}

export default function OutlineName(props: { kind: NameKind; label: string; class?: string }) {
  return (
    <span data-label class={`truncate ${NAME_CLASS[props.kind]} ${props.class ?? ""}`}>
      {props.label}
    </span>
  );
}
