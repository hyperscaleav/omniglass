// What a person is told before a delete that takes other components' history
// with it (#3820). A service keeps what it reports about other components on
// itself, so deleting it takes that history from their pages too. The server
// counts those components and names none, since some may be outside what the
// reader may see. Nothing is said when the count is 0.
export function historyWarning(count: number, kind: "component" | "outpost"): string | null {
  if (count <= 0) return null;
  const one = count === 1;
  const reporter = kind === "component" ? "this component" : "this outpost's platform component";
  return (
    `${one ? "1 other component loses" : `${count} other components lose`} history if you delete this. ` +
    `What ${reporter} reported about ${one ? "that component" : "them"} is stored on it, so it goes from ${one ? "its page" : "their pages"} too. ` +
    `To keep that history, end the ${one ? "relationship" : "relationships"} and keep this ${kind}.`
  );
}

// WARNING_UNKNOWN is what the dialog says when the count could not be read:
// the person may still delete, knowing that it was not checked.
export const WARNING_UNKNOWN = "Could not check whether other components lose history if you delete this.";
