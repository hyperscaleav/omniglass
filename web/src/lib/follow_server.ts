import { createEffect, untrack } from "solid-js";

// The one rule every form save follows (#4239, #4203). Each field has a base:
// what the form showed when the person last had it untouched.
//
// 1. A write that lands moves the base of only the fields it sent, to the value
//    sent. It never touches the draft.
// 2. A read gives a field whose draft equals its base the server's value, for
//    both. Any other field keeps both.
// 3. A save sends the fields whose draft differs from their base (changedKeys).
//
// "Differs" is one test for all three, on what a save would send (Units): a box
// that would save as its base does is not touched, whatever was typed and taken
// back, so a read updates it and the page shows what is stored. Keys in one
// unit are one field: touching one holds them all, one that differs sends them
// all, and landing moves all their bases, since part of them would store a mix
// neither person saw.
//
// So a base never takes a value the form did not show or send: not the server's
// whole row after a save, which holds other people's newest values.

// Units says how a form's fields are saved: the keys that are one field, and
// what a save makes of them. A key in no unit is its own, sent as it is.
export type Units<T> = readonly { keys: readonly (keyof T)[]; sent: (fields: T) => unknown }[];

// untouched says two values would save alike.
export const untouched = (base: unknown, draft: unknown): boolean => JSON.stringify(base) === JSON.stringify(draft);

// every is every key of the fields, in exactly one unit.
function every<T extends object>(fields: T, units: Units<T>): Units<T> {
  const named = new Set(units.flatMap((u) => u.keys));
  const rest = (Object.keys(fields) as (keyof T)[]).filter((k) => !named.has(k));
  return [...units, ...rest.map((k) => ({ keys: [k], sent: (f: T) => f[k] }))];
}

// changedKeys names the fields a save sends (rule 3), and whose bases it moves.
export function changedKeys<T extends object>(base: T, draft: T, units: Units<T> = []): (keyof T)[] {
  return every(draft, units).filter((u) => !untouched(u.sent(base), u.sent(draft))).flatMap((u) => u.keys);
}

// typedSince says whether a form holds something typed after its save was
// pressed, which closing it would lose (#4404). sent is the fields as that save
// took them. A field a read gave the server's value holds its base, so it is
// not typing.
export function typedSince<T extends object>(base: T, sent: T, now: T, units: Units<T> = []): boolean {
  const since = new Set(changedKeys(sent, now, units));
  return changedKeys(base, now, units).some((k) => since.has(k));
}

// unsavedIn is the one question leaving, Save and the notice all ask (#4404):
// does the form hold something a save would send?
export const unsavedIn = <T extends object>(base: T, now: T, units: Units<T> = []): boolean => changedKeys(base, now, units).length > 0;

// readFields is rule 2. An untouched unit takes the server's values when they
// are not the ones its base holds; else it keeps the draft as typed, so a read
// that brings nothing new does not tidy a box being typed in.
export function readFields<T extends object>(base: T, draft: T, server: T, units: Units<T> = []): { base: T; draft: T } {
  const next = { base: { ...base }, draft: { ...draft } };
  for (const u of every(server, units)) {
    if (!untouched(u.sent(base), u.sent(draft)) || u.keys.every((k) => untouched(base[k], server[k]))) continue;
    for (const k of u.keys) next.base[k] = next.draft[k] = server[k];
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
  units?: () => Units<F>;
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
    const next = form.base && draft ? readFields(form.base, draft, server, o.units ? untrack(o.units) : []) : { base: server, draft: server };
    form.base = next.base;
    if (!draft || !untouched(next.draft, draft)) o.load(next.draft);
  });
  return form;
}
