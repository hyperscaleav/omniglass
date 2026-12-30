// A save sends exactly what the person changed (#4182, #4183). A form keeps its
// fields as it opened, in the shape the server takes, and sends the ones that
// differ now. So a field nobody touched is never written over what someone else
// has saved since, and a field the person emptied is a change like any other.
//
// An empty field must be written as the server's way of clearing it ("", [] or
// null), never as undefined: undefined is a field the form does not state at
// all, and is left out.

import { NoAnswerError } from "../api/client";

// changedFields is the part of `saved` that differs from `opened`.
export function changedFields<T extends object>(opened: T, saved: T): Partial<T> {
  const out: Partial<T> = {};
  for (const k of Object.keys(saved) as (keyof T)[]) {
    if (saved[k] !== undefined && !sameValue(opened[k], saved[k])) out[k] = saved[k];
  }
  return out;
}

// hasChanges says whether there is anything to send.
export const hasChanges = (changes: object): boolean => Object.keys(changes).length > 0;

function sameValue(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const x = a as Record<string, unknown>;
  const y = b as Record<string, unknown>;
  const keys = Object.keys(x);
  return keys.length === Object.keys(y).length && keys.every((k) => k in y && sameValue(x[k], y[k]));
}

// AFTER A LOST ANSWER (#4184): the one rule every Save follows.
//
// 1. What the person asked for is theirs. Only their clicks and typing change
//    it. A page read never adds to it, drops from it or counts as an undo.
// 2. The next Save first reads what is stored, and stops if it cannot.
// 3. Then it sends only the steps from what is stored to what is asked for, for
//    what this form touched. It removes from a list only what the person took
//    out, or took back, themselves.
// 4. A single value: if what is stored is neither what was sent nor what the
//    form had before sending, someone else changed it, and a Save that asks for
//    nothing new leaves it. An old value put back is sent only when the read
//    shows the lost value stored.
//
// createUnsure remembers the writes that got no answer and does the read (2),
// baseline and rebase are (4), and lib/staged's resettle is (3) for lists.
export function createUnsure<M = string>() {
  let marks: M[] = [];
  return {
    async sent<R>(what: M | M[], write: Promise<R>): Promise<R> {
      try {
        return await write;
      } catch (e) {
        if (e instanceof NoAnswerError) marks.push(...[what].flat() as M[]);
        throw e;
      }
    },
    any: () => marks.length > 0,
    // An unknown this form did not send itself, or one still not shown.
    keep: (...what: M[]) => void marks.push(...what),
    // The person's clicks since (lib/staged clicked), and writes something else
    // has since taken over: `change` gives each mark back, or nothing to drop it.
    amend: (change: (mark: M) => M | undefined) =>
      void (marks = marks.flatMap((m) => change(m) ?? [])),
    // What is stored now, and what was unknown until this read told us.
    async settle<R>(read: () => Promise<R>): Promise<{ now: R; marks: M[] } | undefined> {
      if (!marks.length) return undefined;
      const now = await read();
      const was = marks;
      marks = [];
      return { now, marks: was };
    },
    clear: () => void (marks = []),
  };
}

// A single value whose write got no answer: what was sent, and what the form
// compared with when it sent it.
export type FieldMark = { field: string; sent: unknown; was: unknown };

export const fieldMarks = (opened: object, changed: object): FieldMark[] =>
  Object.entries(changed).map(([field, sent]) => ({ field, sent, was: (opened as Record<string, unknown>)[field] }));

// baseline is what to compare the value now asked for with, once the read shows
// what is stored. A Save sends it only when the two differ.
export function baseline<T>(mark: { sent: unknown; was: unknown }, stored: T, asked: T): T {
  if (sameValue(stored, mark.sent)) return stored;
  // The old value put back: it never landed, or someone has changed it since.
  if (sameValue(asked, mark.was)) return asked;
  // Nothing new asked for, over someone else's change.
  if (sameValue(asked, mark.sent) && !sameValue(stored, mark.was)) return asked;
  return stored;
}

// rebase sets what each unknown field is compared with from here on.
export function rebase<T extends object>(opened: T, asked: object, marks: FieldMark[], stored: object): void {
  const to = opened as Record<string, unknown>;
  const want = asked as Record<string, unknown>;
  const now = stored as Record<string, unknown>;
  for (const m of marks) to[m.field] = baseline(m, now[m.field], want[m.field]);
}
