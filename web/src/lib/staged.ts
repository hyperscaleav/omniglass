// staged is what a person has changed on a list but not saved yet: rows to add
// and stored rows to remove. It is theirs, so it is kept apart from the list and
// laid over whatever the server last sent. A page reads its data again whenever
// its browser tab is come back to; with nothing copied from the list, a re-read
// has nothing to clear (#4192). Only the editor clears it: on a save that
// worked, on Cancel, or when it turns to another person or group.
//
// `same` says whether two rows mean the same thing (a role at a scope, a claim
// value). A stored row also has an id, which these functions compare themselves.

export type Staged<A, C> = { adds: A[]; removes: C[] };
type Same<A, C> = (a: A | C, b: A | C) => boolean;

export const nothingStaged = <A, C>(): Staged<A, C> => ({ adds: [], removes: [] });

const idOf = (x: object): unknown => ("id" in x ? x.id : undefined);

function matches<A extends object, C extends { id: string }>(a: A | C, b: A | C, same: Same<A, C>): boolean {
  // The row itself, whatever `same` can tell by its values: a staged grant for a
  // role name two roles share must still come out when its chip is pressed.
  return a === b || (idOf(a) !== undefined && idOf(a) === idOf(b)) || same(a, b);
}

// mergeStaged lays the staged changes over the stored list as it now reads. What
// comes out is exactly what is shown and what a save sends, all as the server
// last had it: a removal of a row that is gone is done, and an addition that is
// stored now is not sent twice. A removal goes by the row's id, and by its
// meaning only when that id is gone: taken away and given back, it is still a
// row this person wants removed.
export function mergeStaged<A extends object, C extends { id: string }>(
  current: C[], staged: Staged<A, C>, same: Same<A, C>,
): { kept: C[]; removes: C[]; adds: A[] } {
  const gone = new Set<C>();
  for (const r of staged.removes) {
    const byId = current.filter((c) => c.id === r.id);
    for (const c of byId.length ? byId : current.filter((c) => same(r, c))) gone.add(c);
  }
  return {
    kept: current.filter((c) => !gone.has(c)),
    removes: current.filter((c) => gone.has(c)),
    adds: staged.adds.filter((a) => !current.some((c) => same(a, c))),
  };
}

// stageAdd stages an addition once. A removal of the same thing goes with it:
// adding back a row that is still stored then changes nothing, and adding one
// whose removal is already done is sent like any other.
export function stageAdd<A extends object, C extends { id: string }>(staged: Staged<A, C>, add: A, same: Same<A, C>): Staged<A, C> {
  if (staged.adds.some((a) => matches(add, a, same))) return staged;
  const rest = unstage(staged, add, same);
  return { ...rest, adds: [...rest.adds, add] };
}

// stageRemove marks a stored row for removal. An addition of the same thing goes
// with it, so a staged row that someone else stored first can still be removed.
export function stageRemove<A extends object, C extends { id: string }>(staged: Staged<A, C>, row: C, same: Same<A, C>): Staged<A, C> {
  const rest = unstage(staged, row, same);
  return { ...rest, removes: [...rest.removes, row] };
}

// unstage takes back whatever is staged for this row.
export function unstage<A extends object, C extends { id: string }>(staged: Staged<A, C>, item: A | C, same: Same<A, C>): Staged<A, C> {
  return {
    adds: staged.adds.filter((a) => !matches(item, a, same)),
    removes: staged.removes.filter((r) => !matches(item, r, same)),
  };
}

// Mark is a change whose write got no answer (#4184). `wants` is the person's
// last click on that item since it was sent: in the list, or out of it. With no
// click, they still want what was sent.
export type Mark<A, C> = ({ op: "add"; item: A } | { op: "remove"; item: C }) & { wants?: boolean };

// clicked records such a click on the marks for this item. Every control that
// puts an item in or takes it out calls it. Nothing else may: a change that is
// merely gone from what is staged was not taken back.
export function clicked<A extends object, C extends { id: string }>(item: A | C, wants: boolean, same: Same<A, C>) {
  return <M extends Mark<A, C>>(mark: M): M => (matches(item, mark.item, same) ? { ...mark, wants } : mark);
}

// resettle is step 3 of the rule after a lost answer (lib/changes), for lists:
// it lines what is staged up with the list as a Save has just read it. For each
// unknown change it stages the step from what is stored to what the person
// wants, or drops what is already so. Only a Save calls it.
export function resettle<A extends object, C extends { id: string }>(
  staged: Staged<A, C>, marks: Mark<A, C>[], current: C[], same: Same<A, C>, asAdd: (row: C) => A,
): Staged<A, C> {
  let next = staged;
  for (const m of marks) {
    const stored = current.filter((c) => matches(m.item, c, same));
    if (!(m.wants ?? m.op === "add")) {
      next = unstage(next, m.item, same);
      for (const c of stored) next = stageRemove(next, c, same);
    } else if (stored.length) {
      next = unstage(next, m.item, same);
    } else {
      next = stageAdd(next, m.op === "add" ? m.item : asAdd(m.item), same);
    }
  }
  const { adds, removes } = mergeStaged(current, next, same);
  return { adds, removes };
}
