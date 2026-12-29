import { createEffect, untrack } from "solid-js";

// The one rule every form save follows (#4239, #4203). Each field has a base:
// what the form showed when the person last had it untouched.
//
// 1. A write that lands moves the base of only the fields it sent, to the value
//    sent. It never touches the draft.
// 2. A read gives a field whose draft equals its base the server's value, for
//    both. Any other field keeps both.
// 3. A save sends the fields whose draft differs from their base (changedWith).
//
// Fields held together are one field to all three: touching one holds them all,
// one that differs sends them all, and landing moves all their bases. Sending
// part of them would store a mix neither person saw.
//
// So a base never takes a value the form did not show or send: not the server's
// whole row after a save, which holds other people's newest values.

// untouched says a field still holds its base.
export const untouched = (base: unknown, draft: unknown): boolean => JSON.stringify(base) === JSON.stringify(draft);

// changedKeys names the fields a save sends (rule 3), and whose bases it moves.
export function changedKeys<T extends object>(base: T, draft: T, together: readonly (keyof T)[] = []): (keyof T)[] {
  const differ = (k: keyof T) => !untouched(base[k], draft[k]);
  const all = together.some(differ);
  return (Object.keys(draft) as (keyof T)[]).filter((k) => differ(k) || (all && together.includes(k)));
}

// changedWith is those fields' values, the body of a write.
export function changedWith<T extends object>(base: T, draft: T, together: readonly (keyof T)[] = []): Partial<T> {
  return Object.fromEntries(changedKeys(base, draft, together).map((k) => [k, draft[k]])) as Partial<T>;
}

// readFields is rule 2.
export function readFields<T extends object>(base: T, draft: T, server: T, together: readonly (keyof T)[] = []): { base: T; draft: T } {
  const next = { base: { ...base }, draft: { ...draft } };
  const held = together.some((k) => !untouched(base[k], draft[k]));
  for (const k of Object.keys(server) as (keyof T)[]) {
    if (untouched(base[k], draft[k]) && !(held && together.includes(k))) next.base[k] = next.draft[k] = server[k];
  }
  return next;
}

// landedFields is rule 1: sent is the draft as the write took it, keys the
// fields that were in the request.
export function landedFields<T extends object>(base: T, sent: T, keys: readonly (keyof T)[]): T {
  const next = { ...base };
  for (const k of keys) next[k] = sent[k];
  return next;
}

// followServer holds an open form to the rule. The form is built once and fed
// the live row as a prop. It must not be built from the row (a keyed Show, or a
// function in the JSX that reads it): each read hands back a new object, so that
// builds the form again, empty of what was typed.
export function followServer<R, F extends object>(o: {
  row: () => R | undefined;
  // A row's fields, and the fields the form holds now: the same shape.
  fieldsOf: (row: R) => F;
  draft: () => F | undefined;
  load: (draft: F) => void;
  together?: readonly (keyof F)[];
}): { base: F | undefined; landed: (sent: F, keys: readonly (keyof F)[]) => void } {
  const first = untrack(o.row);
  const form = {
    base: first === undefined ? undefined : untrack(() => o.fieldsOf(first)),
    landed: (sent: F, keys: readonly (keyof F)[]) => {
      if (form.base) form.base = landedFields(form.base, sent, keys);
    },
  };
  const read = () => {
    const row = o.row();
    return row === undefined ? undefined : o.fieldsOf(row);
  };
  createEffect(read, (server) => {
    if (server === undefined) return;
    const draft = untrack(o.draft);
    const next = form.base && draft ? readFields(form.base, draft, server, o.together) : { base: server, draft: server };
    form.base = next.base;
    if (!draft || !untouched(next.draft, draft)) o.load(next.draft);
  });
  return form;
}
