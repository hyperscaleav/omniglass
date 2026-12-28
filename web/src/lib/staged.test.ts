import { describe, it, expect } from "vitest";
import { mergeStaged, nothingStaged, stageAdd, stageRemove, unstage, type Staged } from "./staged";

// What a person has staged belongs to them: it is laid over the stored list as
// it now reads, so no re-read can clear it (#4192).
type Row = { id: string; key: string };
type Add = { key: string };
const same = (a: Add | Row, b: Add | Row) => a.key === b.key;
const row = (id: string, key = id): Row => ({ id, key });
const staged = (adds: string[], removes: Row[] = []): Staged<Add, Row> => ({ adds: adds.map((key) => ({ key })), removes });

describe("mergeStaged", () => {
  it("shows the stored list as it is when nothing is staged", () => {
    expect(mergeStaged([row("a")], nothingStaged<Add, Row>(), same)).toEqual({ kept: [row("a")], removes: [], adds: [] });
  });

  it("keeps what is staged when the stored list gained a row", () => {
    const m = mergeStaged([row("a"), row("b")], staged(["n"], [row("a")]), same);
    expect(m).toEqual({ kept: [row("b")], removes: [row("a")], adds: [{ key: "n" }] });
  });

  it("counts a removal as done when the row is already gone", () => {
    expect(mergeStaged([row("b")], staged([], [row("a")]), same)).toEqual({ kept: [row("b")], removes: [], adds: [] });
  });

  it("does not send an addition that is stored now", () => {
    expect(mergeStaged([row("9", "n")], staged(["n"]), same)).toEqual({ kept: [row("9", "n")], removes: [], adds: [] });
  });

  it("still removes a row that was taken away and given back, by the id it has now", () => {
    expect(mergeStaged([row("a2", "x")], staged([], [row("a1", "x")]), same).removes).toEqual([row("a2", "x")]);
  });

  it("still removes a row that reads differently now, by its id", () => {
    expect(mergeStaged([row("a1", "renamed")], staged([], [row("a1", "x")]), same).removes).toEqual([row("a1", "renamed")]);
  });

  it("removes only the row that was picked when another row means the same", () => {
    expect(mergeStaged([row("a", "x"), row("b", "x")], staged([], [row("a", "x")]), same)).toEqual({ kept: [row("b", "x")], removes: [row("a", "x")], adds: [] });
  });

  it("forgets nothing: a list that reads empty for a moment does not lose the removal", () => {
    const s = staged([], [row("a")]);
    expect(mergeStaged([], s, same).removes).toEqual([]);
    expect(mergeStaged([row("a")], s, same).removes).toEqual([row("a")]);
  });
});

describe("staging", () => {
  const none = nothingStaged<Add, Row>();
  it("stages an addition once", () => {
    const s = stageAdd(stageAdd(none, { key: "n" }, same), { key: "n" }, same);
    expect(s.adds).toEqual([{ key: "n" }]);
  });
  it("adding back what was marked for removal undoes the removal", () => {
    const s = stageAdd(stageRemove(none, row("a"), same), { key: "a" }, same);
    expect(mergeStaged([row("a")], s, same)).toEqual({ kept: [row("a")], removes: [], adds: [] });
  });
  it("adding a row whose staged removal is already done sends the addition", () => {
    const s = stageAdd(stageRemove(none, row("a"), same), { key: "a" }, same);
    expect(mergeStaged([], s, same)).toEqual({ kept: [], removes: [], adds: [{ key: "a" }] });
  });
  it("removing a row whose staged addition has landed removes it", () => {
    const s = stageRemove(staged(["n"]), row("9", "n"), same);
    expect(mergeStaged([row("9", "n")], s, same)).toEqual({ kept: [], removes: [row("9", "n")], adds: [] });
  });
  it("unstage takes back an addition or a removal", () => {
    expect(unstage(staged(["n"]), { key: "n" }, same)).toEqual(none);
    expect(unstage(staged([], [row("a")]), row("a"), same)).toEqual(none);
  });
});
