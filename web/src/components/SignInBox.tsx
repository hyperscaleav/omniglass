import { Show, onCleanup } from "solid-js";
import ModalDialog, { DialogDescription, DialogHeading } from "./ui/ModalDialog";
import SignInForm from "./SignInForm";
import { layerStyle } from "../lib/layers";
import { onHold, pageHeld, pagePerson, signInNeeded } from "../lib/session_gate";

// SignInBox opens over the page when the session ends under somebody at work
// (#4194), so what they typed stays where it is. One box, however many requests
// were refused: it follows the session gate, which holds the page's requests
// until the same person is back. There is no way to close it but to sign in.
// It does not open on the sign-in page.
//
// It is drawn in a host of its own, first in the body, and while it is open
// everything else in the body is inert: the page, its drawers and its toasts take
// no input and are out of the accessibility tree.
export default function SignInBox() {
  const host = document.createElement("div");
  host.dataset.signInBox = "";
  // Kobalte's own mark for what an open dialog must not hide from a screen reader
  // or count as outside it, so the page's dialogs stay open under this one. It is
  // looked for inside what is added to the body, so it cannot be on host itself.
  const layer = host.appendChild(document.createElement("div"));
  layer.dataset.kbTopLayer = "";
  // The sign-in page is a sign-in form itself: a second one over it would only
  // hide it (#4436). Its form lets the page's requests go on, as the box would.
  const onSignInPage = () => window.location.pathname.endsWith("/login");
  let unseal: (() => void) | undefined;
  const cover = (held: boolean) => {
    unseal?.();
    unseal = held && !onSignInPage() ? sealBehind(host) : undefined;
  };
  onCleanup(onHold(cover));
  onCleanup(() => {
    cover(false);
    host.remove();
  });
  if (pageHeld()) cover(true);

  return (
    <Show when={signInNeeded() && !onSignInPage()}>
      <ModalDialog
        open
        onClose={() => {}}
        mount={layer}
        style={layerStyle("signIn")}
        frameClass="fixed inset-0 grid place-items-center overflow-y-auto p-4"
        class="w-full max-w-sm rounded-box border border-base-300 bg-base-200 p-6 shadow-xl outline-none"
        // Never a button that leaves the page: a stray Enter would lose the typing.
        initialFocus={(panel) => panel.querySelector<HTMLElement>("input") ?? panel}
        data-testid="sign-in-box"
      >
        <div class="flex flex-col gap-4">
          <div>
            <DialogHeading class="text-base font-semibold">Your session ended</DialogHeading>
            <DialogDescription class="mt-1.5 text-sm text-muted">
              Sign in again to carry on.
              <Show when={pagePerson()?.proven}> What you typed is still here.</Show>
            </DialogDescription>
          </div>
          <SignInForm over />
        </div>
      </ModalDialog>
    </Show>
  );
}

// sealBehind puts host first in the body and makes everything beside it inert,
// whatever is added later included, and keeps every key press to the box: the
// console's own shortcuts listen on the window and the document, past any inert.
// It returns what undoes it.
export function sealBehind(host: HTMLElement): () => void {
  const sealed = new Set<Element>();
  const seal = () => {
    for (const el of document.body.children) {
      if (el === host || el.hasAttribute("inert")) continue;
      el.setAttribute("inert", "");
      sealed.add(el);
    }
  };
  document.body.prepend(host);
  seal();
  const added = new MutationObserver(seal);
  added.observe(document.body, { childList: true });
  // Tab goes on up: the dialog keeps it inside.
  const inside = (e: KeyboardEvent) => {
    if (e.key !== "Tab") e.stopPropagation();
  };
  const outside = (e: KeyboardEvent) => {
    if (!host.contains(e.target as Node)) e.stopImmediatePropagation();
  };
  host.addEventListener("keydown", inside);
  window.addEventListener("keydown", outside, true);
  return () => {
    added.disconnect();
    host.removeEventListener("keydown", inside);
    window.removeEventListener("keydown", outside, true);
    for (const el of sealed) el.removeAttribute("inert");
    host.remove();
  };
}
