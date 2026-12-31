// What a form says when a save went through while more was typed (#4404).
import { toast } from "./toast";

// The form stays open, so it says this beside its Save button.
export const SAVED_REST = "Saved. What you typed after pressing Save is not saved yet.";
// A create closes its form, and an add row cannot send its late text again.
export const madeBeforeTyping = (name: string, how: "was added" | "was created", button: "Add" | "Create") =>
  `${name} ${how}. What you typed after pressing ${button} was not saved.`;
export const tellCreatedBeforeTyping = (name: string) => void toast.warning(madeBeforeTyping(name, "was created", "Create"));
