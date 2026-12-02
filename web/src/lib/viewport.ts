import { createSignal, onCleanup, type Accessor } from "solid-js";

// The shell's one phone breakpoint (#1879): below Tailwind's `md` (768px) the
// nav rail leaves the page and becomes a drawer opened from the top bar, so the
// page body gets the viewport. Kept as one constant so the CSS classes that say
// `md:` and the script that says "phone" cannot drift apart.
export const PHONE_QUERY = "(max-width: 767.98px)";

// The top bar's own small breakpoint (Tailwind `sm`, 640px): below it the path
// line shows only its last crumb and folds the rest into the menu (#2592).
export const SMALL_QUERY = "(max-width: 639.98px)";

// createPhone tracks whether the viewport is below the phone breakpoint. A host
// with no matchMedia (a test DOM) is a desktop, so the rail stays inline.
export function createPhone(query: string = PHONE_QUERY): Accessor<boolean> {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") return () => false;
  const mq = window.matchMedia(query);
  const [phone, setPhone] = createSignal(mq.matches);
  const onChange = (e: MediaQueryListEvent) => setPhone(e.matches);
  mq.addEventListener("change", onChange);
  onCleanup(() => mq.removeEventListener("change", onChange));
  return phone;
}
