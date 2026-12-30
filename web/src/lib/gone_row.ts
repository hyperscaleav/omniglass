// What a list says when the row someone was editing is gone (#4208). The row
// takes its form with it, so the list says it, once, naming the row, and drops
// it at the next thing done on the list.
import { createSignal } from "solid-js";

export function goneNotice() {
  const [notice, setNotice] = createSignal<string | null>(null);
  return {
    notice,
    // typed says the person had changed something the row can no longer take.
    say: (row: string, why: string, typed: boolean) => setNotice(`${row}: ${why}.${typed ? " What you typed was not saved." : ""}`),
    clear: () => setNotice(null),
    // The list's own ref: a click anywhere in it is the next thing done.
    watch: (el: HTMLElement) => el.addEventListener("click", () => setNotice(null), true),
  };
}
