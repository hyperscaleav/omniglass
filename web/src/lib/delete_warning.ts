import type { DeletePreviewOutputBody } from "../api/api.gen";

// What a delete takes from other components and systems, as the server counts it
// (#3820). It names none of them, since some may be outside what the reader may
// see.
export type HistoryLost = Pick<DeletePreviewOutputBody, "components_losing_history" | "systems_losing_history">;

const count = (n: number, one: string) => (n === 1 ? `1 ${one}` : `${n} ${one}s`);

// historyWarning is what a person is told before a delete that takes history
// from others, or null when it takes none. The CLI says the same
// (internal/cli/delete_warning.go).
export function historyWarning(lost: HistoryLost, kind: "component" | "outpost"): string | null {
  const { components_losing_history: components, systems_losing_history: systems } = lost;
  const who = [components && count(components, "other component"), systems && count(systems, "system")].filter(Boolean);
  if (who.length === 0) return null;
  return (
    `${who.join(" and ")} ${components + systems === 1 ? "loses" : "lose"} history if you delete this. ` +
    `Everything this ${kind} reported about them goes with it. ` +
    `To keep that history, end the relationships and keep this ${kind}.`
  );
}

// WARNING_UNKNOWN is what the dialog says when the count could not be read:
// the person may still delete, knowing that it was not checked.
export const WARNING_UNKNOWN = "Could not check whether anything else loses history if you delete this.";
