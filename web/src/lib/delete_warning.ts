import type { DeletePreviewOutputBody } from "../api/api.gen";
import type { Warning } from "./confirm_store";

// What a delete takes from other components and systems, as the server counts it
// (#3820). It names none of them, since some may be outside what the reader may
// see.
export type HistoryLost = Pick<DeletePreviewOutputBody, "components_losing_history" | "systems_losing_history" | "systems_with_empty_slot" | "refusal">;

const count = (n: number, one: string) => (n === 1 ? `1 ${one}` : `${n} ${one}s`);

// historyWarning is what a person is told before a delete that takes history
// from others or leaves a system with an empty slot, or null when it does neither. The CLI says the same
// (internal/cli/delete_warning.go). One the server would refuse says why, in the
// server's words, and nothing else: there is nothing to weigh up.
export function historyWarning(lost: HistoryLost, kind: "component" | "outpost"): Warning | null {
  if (lost.refusal) return { text: lost.refusal, refused: true };
  const { components_losing_history: components, systems_losing_history: systems, systems_with_empty_slot: empty } = lost;
  const who = [components && count(components, "other component"), systems && count(systems, "system")].filter(Boolean);
  // A service that fills a slot on each system it serves leaves them (#3756).
  const emptied = empty ? `${count(empty, "system")} ${empty === 1 ? "has" : "have"} a slot left empty` : "";
  if (who.length === 0) return emptied ? { text: `${emptied} if you delete this.` } : null;
  const text =
    `${who.join(" and ")} ${components + systems === 1 ? "loses" : "lose"} history if you delete this. ` +
    `Everything this ${kind} reported about them goes with it. ` +
    (emptied ? `${emptied}. ` : "") +
    `To keep that history, end the relationships and keep this ${kind}.`;
  return { text };
}

// WARNING_UNKNOWN is what the dialog says when the count could not be read:
// the person may still delete, knowing that it was not checked.
export const WARNING_UNKNOWN: Warning = { text: "Could not check whether anything else loses history if you delete this." };
