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

// createUnsure remembers the writes that got no answer (#4184). What they
// touched is unknown until a read made after them works, and the row the page
// holds, or a read that failed, settles nothing. So a Save calls settle first:
// it reads again, and a read that fails stops the Save with its own error.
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
