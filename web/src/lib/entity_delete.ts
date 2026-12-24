import type { BladeDestructive } from "./blades";
import { confirmDelete } from "./confirm";
import type { Warning } from "./confirm_store";

// The detail body's destructive action (#799, shared by both hosts since
// #2423): Delete addresses by uuid (a duplicate name under another parent is
// legal) and confirms first, in the one confirm dialog (#2463). The delete
// runs inside that dialog: a refusal keeps it open and names what is in the
// way (the 409's blockers, each with its own link and delete), so the
// operator clears them and retries without leaving. Only a success leaves,
// by the host's own way out (a blade closes its stack, a page goes back to
// Explore). The dialog owns the delete's failure, so the hook returns none.
export function useEntityDelete(opts: {
  kindLabel: string;
  id: string;
  name: () => string | undefined;
  actions: () => string[];
  remove: (id: string) => Promise<unknown>;
  invalidate: () => unknown;
  onDeleted: () => void;
  consequence?: string;
  // What else the delete costs, asked as the dialog opens (lib/confirm).
  warning?: (id: string) => Promise<Warning | null>;
}) {
  const destructive = (): BladeDestructive | undefined =>
    opts.actions().includes("delete")
      ? {
          label: "Delete",
          tone: "danger" as const,
          onClick: async () => {
            // The id is read once, at the click: clearing a blocker in the
            // dialog can refetch the body under it (a sole system's location
            // section goes when its system does), and the retry must still
            // address the row the operator asked to delete.
            const name = opts.name();
            const id = opts.id;
            if (!name || !id) return;
            const done = await confirmDelete({ kind: opts.kindLabel, name, consequence: opts.consequence, warning: opts.warning && (() => opts.warning!(id)), run: () => opts.remove(id) });
            if (!done) return;
            opts.onDeleted();
            await opts.invalidate();
          },
        }
      : undefined;
  return { destructive };
}
