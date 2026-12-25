// slotWorth is what a slot adds to an alarm row's "on" cell (#4050): the slot
// labels the component's own label does not already say. A slot is dropped when
// it is the same word as the label, or the label with a number after it ("Main
// Display 2" in the slot "Main Display"). "UCC Platform" in "Meeting service"
// keeps both. Empty when nothing is left.
const norm = (s: string): string => s.trim().replace(/\s+/g, " ").toLowerCase();

export function slotWorth(label: string, slots: string): string {
  const l = norm(label);
  const bare = l.replace(/\s*\d+$/, "");
  return slots
    .split(",")
    .map((s) => s.trim())
    .filter((s) => s !== "" && norm(s) !== l && norm(s) !== bare)
    .join(", ");
}
