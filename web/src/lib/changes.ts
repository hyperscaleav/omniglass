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

// landedOf is the part of a save that failed which the record, read again, now
// holds as sent: it landed, so the form compares with it from here on. This
// covers a write whose answer was lost.
export function landedOf<T extends object>(tried: Partial<T>, now: T): Partial<T> {
  const out: Partial<T> = {};
  for (const k of Object.keys(tried) as (keyof T)[]) if (sameValue(tried[k], now[k])) out[k] = tried[k];
  return out;
}

// createUnsure keeps the fields of a write that got no answer. The server may
// hold what was sent or what was there before, and the page may not have read
// it since, so those fields are sent again whatever the form last knew.
export function createUnsure() {
  const fields = new Set<string>();
  return {
    changed<T extends object>(opened: T, saved: T): Partial<T> {
      const known = { ...opened } as Record<string, unknown>;
      fields.forEach((f) => (known[f] = undefined));
      return changedFields(known as T, saved);
    },
    has: (field: string) => fields.has(field),
    async sent<R>(names: string[], write: Promise<R>): Promise<R> {
      try {
        const done = await write;
        names.forEach((f) => fields.delete(f));
        return done;
      } catch (e) {
        if (e instanceof NoAnswerError) names.forEach((f) => fields.add(f));
        throw e;
      }
    },
    // A read showed it stored as sent.
    read: (landed: object) => Object.keys(landed).forEach((f) => fields.delete(f)),
    clear: () => fields.clear(),
  };
}
