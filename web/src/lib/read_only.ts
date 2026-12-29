import { createSignal } from "solid-js";
import { actingAs } from "./impersonation";

// The one rule for a read-only session (#4252): a guest, or a View as session.
// What a person MAY do decides which buttons show (can, in lib/auth). Whether the
// session is read-only greys the ones that would change something. The shared
// controls (Button, Menu, Popover, the form and blade action slots) read it here,
// so a page writes nothing: a control counts as changing something unless it is
// marked `reads`. A handler on anything else that writes goes through `changing`.
// read-only-guard.test.ts fails a control that skips both.
//
// A hint only: the server refuses each write itself (guestAdmits, internal/api/auth.go),
// and `reads` follows its rule, so a POST that only asks something is a read.

const [readOnly, setReadOnly] = createSignal(false, { ownedWrite: true });
export { readOnly };

// noteReadOnly keeps what GET /auth/me last said. Only lib/auth calls it.
export const noteReadOnly = (is: boolean): void => void setReadOnly(is);

// readOnlyReason is why a control that changes something is grey, or undefined.
export function readOnlyReason(): string | undefined {
  if (!readOnly()) return undefined;
  const viewed = actingAs();
  return viewed ? `Read-only while you view as ${viewed.target}` : "Read-only: a guest cannot change anything";
}

// withReason is a grey control's hint: what it does, then why it is off.
export const withReason = (title: string | undefined, reason: string): string => (title ? `${title}. ${reason}` : reason);

// Enter in a form's field submits it without its button, so no form submits in a
// read-only session unless it says data-reads (a sign-in, a time range). Every
// form passes here on its way to its own onSubmit.
if (typeof document !== "undefined") {
  document.addEventListener(
    "submit",
    (e) => {
      if (!readOnly() || (e.target as Element).hasAttribute("data-reads")) return;
      e.preventDefault();
      e.stopPropagation();
    },
    true,
  );
}

// changing wraps a handler that changes something and is not a shared control's: a
// key, a drop, a select that saves. It does nothing in a read-only session.
export function changing<A extends unknown[]>(run: (...args: A) => unknown): (...args: A) => void {
  return (...args) => {
    if (!readOnly()) run(...args);
  };
}
