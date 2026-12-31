import { Show, createEffect, createSignal, onCleanup, useContext } from "solid-js";
import type { JSX } from "@solidjs/web";
import ModalDialog, { DialogClose, DialogHeading } from "./ui/ModalDialog";
import ConfirmDialog from "./ui/ConfirmDialog";
import { Trash, X } from "./icons";
import FormActionBar from "./FormActionBar";
import { FormActionsContext, createFormActions } from "../lib/formactions";
import { BladeEditContext } from "../lib/blades";
import { layerStyle } from "../lib/layers";
import { createSlow, holdUnsaved, watchWrites } from "../lib/leave_guard";
import StillSaving from "./StillSaving";
import { DrawerDraftContext, createDrawerDraft } from "../lib/drawerdraft";

// Drawer: a right slide-over on Kobalte Dialog. Kobalte owns focus-trap, focus
// restore, Esc, scroll-lock, and the ARIA wiring; this styles the shell and owns
// the action rail.
//
// The rail belongs to the Drawer, not to the body. A form body registers what its
// buttons DO (see lib/formactions) and renders fields only; this draws the pinned
// bar, exactly as BladeStack draws the blade's. A body that binds nothing gets no
// bar, which is right for a read-only slide-over. headerExtra is a slot beside the
// close button (e.g. a maximize button for a detail blade). footer is a slot
// pinned under the scrolling body for a body whose input is no form submit
// (omnibot's composer, #1167).
//
// A drawer holding typed input asks before Esc, a click outside or the X throws
// it away (#3913, lib/drawerdraft). The body's own Cancel does not ask: that
// button says what it does.
export default function Drawer(props: {
  open: boolean;
  onClose: () => void;
  title: JSX.Element;
  headerExtra?: JSX.Element;
  // A wider panel for a body that reads more than a form (a simulated
  // component's API surface and its answers, #890).
  wide?: boolean;
  footer?: JSX.Element;
  // Over the blade stack (z-index 61 and up), for a panel opened from inside a
  // blade: omnibot, opened over whatever page the person is on.
  above?: boolean;
  children: JSX.Element;
}) {
  // A Drawer opened from inside a blade (a detail body's Issue command or
  // Open simulation, #2423) rises over the stack too, or it opens behind it.
  const inBlade = useContext(BladeEditContext) !== null;
  const layer = () => (props.above || inBlade ? layerStyle("drawerOverBlade") : undefined);
  const actions = createFormActions();
  const draft = createDrawerDraft();
  const [asking, setAsking] = createSignal(false);
  const saving = () => props.open && !!actions.binding()?.busy?.();
  const writes = watchWrites(saving);
  createEffect(() => props.open, (open) => {
    if (open) writes.reset();
    else {
      draft.clear();
      setAsking(false);
    }
  });
  const slow = createSlow(saving);
  const left = () => {
    if (slow() && !actions.binding()?.tell?.()) writes.tell();
  };
  onCleanup(holdUnsaved({ dirty: () => props.open && draft.dirty(), saving, slow, left, modal: true }));
  const close = () => {
    // A save is out: Escape, the X and a click outside do nothing (#4180),
    // until it is slow. Then they close, and a toast says how it ended.
    if (saving() && !slow()) return;
    left();
    if (draft.dirty() && !saving()) setAsking(true);
    else props.onClose();
  };
  const discard = () => {
    setAsking(false);
    draft.clear();
    props.onClose();
  };
  return (
    <>
    <ModalDialog
      open={props.open}
      onClose={close}
      class={["fixed inset-y-0 right-0 z-60 flex w-full flex-col border-l border-base-300 bg-base-100 shadow-2xl", { "max-w-md": !props.wide, "max-w-2xl": !!props.wide }]}
      style={layer()}
    >
      <div ref={(el) => { draft.watch(el); writes.watch(el); }} class="contents">
      <header class="flex items-center justify-between gap-3 border-b border-base-300 px-4 py-3">
        <DialogHeading class="min-w-0 flex-1 truncate text-sm font-semibold">{props.title}</DialogHeading>
        <div class="flex flex-none items-center gap-1">
          <Show when={props.headerExtra}>{props.headerExtra}</Show>
          <DialogClose class="btn btn-quiet btn-sm btn-square" aria-label="Close">
            <X size={16} />
          </DialogClose>
        </div>
      </header>
      <DrawerDraftContext value={draft}>
      <FormActionsContext value={actions}>
        <div class="flex-1 overflow-auto p-5">{props.children}</div>
        <Show when={props.footer}>
          <div class="border-t border-base-300 p-3">{props.footer}</div>
        </Show>
        <StillSaving when={slow()} note={actions.binding()?.slowNote} class="border-t border-base-300 px-4 py-2" />
        <Show when={actions.binding()?.note?.()}>
          {(n) => <p role="status" class="border-t border-base-300 px-4 py-2 text-sm text-warning">{n()}</p>}
        </Show>
        <FormActionBar actions={actions} onLeaveSlow={slow() ? close : undefined} />
      </FormActionsContext>
      </DrawerDraftContext>
      </div>
    </ModalDialog>
    <ConfirmDialog
      open={asking() && props.open}
      onClose={() => setAsking(false)}
      title="Discard what you typed?"
      cancelLabel="Keep editing"
      // A named cancel, so it carries no x (#3886).
      onCancel={() => setAsking(false)}
      reads
      confirmLabel="Discard"
      confirmIcon={Trash}
      tone="danger"
      onConfirm={discard}
      style={inBlade || props.above ? layerStyle("confirmOverDrawer") : undefined}
    >
      <p class="text-sm">It has not been saved.</p>
    </ConfirmDialog>
    </>
  );
}
