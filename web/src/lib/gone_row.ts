// What a list says when the row someone was editing is gone (#4208). The row
// takes its form with it, so the list says it, once, naming the row, and drops
// it at the next thing done on the list.
import { createSignal } from "solid-js";

// A save that got no answer, or only a server or proxy fault, may have landed.
export const mayHaveLanded = (e: unknown): boolean => ((e as { status?: number }).status ?? 500) >= 500;

// What a form has sent whose result is pending or unknown: each value may be
// stored, so only something else was surely never sent.
export function sentInDoubt() {
  let sends: Record<string, unknown>[] = [];
  const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
  return {
    reset: () => void (sends = []),
    // Call what comes back once the answer says the send is no longer in doubt.
    add(values: object) {
      const send = values as Record<string, unknown>;
      sends.push(send);
      return () => void (sends = sends.filter((s) => s !== send));
    },
    unsent: (changed: object) => Object.entries(changed).some(([field, value]) => !sends.some((s) => field in s && same(s[field], value))),
  };
}

export function goneNotice() {
  const [notice, setNotice] = createSignal<string | null>(null);
  // Rows whose own withdraw is out, by the row's identity (two lines may share
  // a name). The value is set when a read dropped the
  // open form in that time: whether it held typing.
  const out = new Map<string, boolean | null>();
  // typed says the person had changed something that was never sent.
  const say = (row: string, why: string, typed: boolean) => setNotice(`${row}: ${why}.${typed ? " What you typed was not saved." : ""}`);
  return {
    notice,
    say,
    clear: () => setNotice(null),
    // A read no longer has the open row. The person's own withdraw is no news.
    missing: (row: string, why: string, typed: boolean, key = row) => (out.has(key) ? void out.set(key, typed) : void say(row, why, typed)),
    // The person's own withdraw, from the DELETE to its answer. open is null
    // unless the row's form is open, and close shuts it.
    async withdraw(row: string, why: string, send: () => Promise<unknown>, r: { key?: string; open: () => boolean | null; listed: () => boolean; close: () => void }) {
      const key = r.key ?? row;
      out.set(key, null);
      try {
        await send();
        r.close();
      } catch (e) {
        const typed = out.get(key) ?? r.open();
        if (typed === null || ((e as { status?: number }).status !== 404 && r.listed())) throw e;
        say(row, why, typed);
        r.close();
      } finally {
        out.delete(key);
      }
    },
    // The list's own ref: a click in it, outside the notice (selecting its
    // words ends in one), is the next thing done.
    watch: (el: HTMLElement) =>
      el.addEventListener("click", (e) => { if (!(e.target as Element).closest('[role="alert"]')) setNotice(null); }, true),
  };
}
