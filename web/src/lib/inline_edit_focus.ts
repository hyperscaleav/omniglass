// Where the keyboard's focus goes when a value is changed in place: a button
// opens a small form, and the form takes the button's place on the page. The
// browser drops the focus of an element that leaves the page, so a keyboard
// user would start again from the top (#3666).

/** focusOnMount is a ref that puts focus in a control as it is drawn. */
export const focusOnMount = (el: HTMLElement): void => queueMicrotask(() => el.focus());

/**
 * returnFocus puts focus back on the button that opened the form, once the
 * form has closed and the button is drawn again. A person who moved elsewhere
 * in the meantime (while a save landed, say) keeps their place.
 */
export function returnFocus(host: () => HTMLElement | undefined, button: (host: HTMLElement) => HTMLElement | null): void {
  setTimeout(() => {
    const el = host();
    if (!el) return;
    const at = document.activeElement;
    if (at && at !== document.body && !el.contains(at)) return;
    button(el)?.focus();
  }, 0);
}
