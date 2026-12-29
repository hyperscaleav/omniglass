import { createEffect, untrack } from "solid-js";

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
  const same = (a: D, b: D) => JSON.stringify(a) === JSON.stringify(b);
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
