import { createEffect, untrack } from "solid-js";

// The one rule every form save follows: a save sends what the person changed
// since the form opened or last saved, compared with what the form held then,
// never with the server's newest. changedFields (lib/changes) is the compare;
// these two keep "what the form held then" true.

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

// keepTyped is what a form holds after part of a save landed: a field the person
// has not touched since the save began takes what landed, and one typed since
// stays. Field by field, so give a nested draft its own call.
export function keepTyped<T extends object>(sent: T, now: T, landed: T): T {
  const out = { ...now };
  for (const k of Object.keys(landed) as (keyof T)[]) {
    if (same(now[k], sent[k])) out[k] = landed[k];
  }
  return out;
}

// followServer keeps an open form in step with the row it edits, without ever
// taking what a person typed (#4239). While the draft still holds what the row
// held, a new read of the row fills the form again. Once the person has changed
// anything, the draft is theirs until they save or close.
//
// A form that uses it is built once and fed the live row as a prop. It must not
// be built from the row (a keyed Show, or a function in the JSX that reads it):
// each read hands back a new object, so that builds the form again, empty of
// what was typed.
export function followServer<R, D>(o: {
  row: () => R | undefined;
  // What the form holds for a row, and what it holds now: the same shape.
  draftOf: (row: R) => D;
  draft: () => D | undefined;
  load: (draft: D) => void;
}): { base: R | undefined } {
  // base is the row the draft was made from, which a save compares with (#4182).
  const form = { base: untrack(o.row) };
  createEffect(o.row, (next) => {
    if (next === undefined) return;
    const draft = o.draft();
    if (form.base !== undefined && draft !== undefined && !same(draft, o.draftOf(form.base))) return;
    form.base = next;
    const fresh = o.draftOf(next);
    if (draft === undefined || !same(draft, fresh)) o.load(fresh);
  });
  return form;
}
