import { describe, expect, it } from "vitest";
import { createUnsure } from "./changes";
import { NoAnswerError } from "../api/client";
import { nothingStaged, resettle, type Staged } from "./staged";

const lost = () => Promise.reject(new NoAnswerError("saved", ""));
const ok = () => Promise.resolve("now");
const down = () => Promise.reject(new NoAnswerError("saved", ""));

describe("createUnsure (#4184)", () => {
  it("has nothing to settle, and reads nothing, when every write was answered", async () => {
    const u = createUnsure();
    await u.sent("name", ok());
    await u.sent("name", Promise.reject(new Error("refused"))).catch(() => {});
    expect(await u.settle(() => Promise.reject(new Error("not asked")))).toBeUndefined();
  });

  for (const [what, reads, settles] of [
    ["a read that works", [ok], true],
    ["a read that fails", [down], false],
    ["two reads that fail", [down, down], false],
    ["a failed read, then one that works", [down, ok], true],
  ] as const) {
    it(`after a lost answer and ${what}`, async () => {
      const u = createUnsure();
      await u.sent("name", lost()).catch(() => {});
      let got: Awaited<ReturnType<typeof u.settle<string>>>;
      for (const read of reads) got = await u.settle(read).catch(() => undefined);
      expect(got).toEqual(settles ? { now: "now", marks: ["name"] } : undefined);
      expect(u.any()).toBe(!settles);
    });
  }

  it("asks for its read only once it is called, after the write", async () => {
    const u = createUnsure();
    const order: string[] = [];
    await u.sent("name", Promise.resolve().then(() => { order.push("write"); throw new NoAnswerError("saved", ""); })).catch(() => {});
    await u.settle(async () => void order.push("read"));
    expect(order).toEqual(["write", "read"]);
  });

  it("forgets on Cancel", async () => {
    const u = createUnsure();
    await u.sent("name", lost()).catch(() => {});
    u.clear();
    expect(u.any()).toBe(false);
  });
});

type Row = { id: string; v: string };
type Add = { v: string };
const same = (a: Add | Row, b: Add | Row) => a.v === b.v;
const add = (v: string): Add => ({ v });
const row = (v: string): Row => ({ id: `id-${v}`, v });
const staged = (adds: string[] = [], removes: string[] = []): Staged<Add, Row> => ({ adds: adds.map(add), removes: removes.map(row) });
const settled = (s: Staged<Add, Row>, op: "add" | "remove", v: string, stored: string[], wants?: boolean) =>
  resettle<Add, Row>(s, [{ ...(op === "add" ? { op, item: add(v) } : { op, item: row(v) }), wants }], stored.map(row), same, (c) => add(c.v));

describe("resettle (#4184)", () => {
  for (const [what, got, want] of [
    ["an add still asked for, and stored, is done", settled(staged(["x"]), "add", "x", ["x"]), staged()],
    ["an add still asked for, and not stored, is sent again", settled(staged(["x"]), "add", "x", []), staged(["x"])],
    ["an add undone, and stored, is removed", settled(nothingStaged(), "add", "x", ["x"], false), staged([], ["x"])],
    ["an add undone, and not stored, is nothing", settled(nothingStaged(), "add", "x", [], false), staged()],
    ["a remove still asked for, and gone, is done", settled(staged([], ["x"]), "remove", "x", []), staged()],
    ["a remove still asked for, and still there, is sent again", settled(staged([], ["x"]), "remove", "x", ["x"]), staged([], ["x"])],
    ["a remove undone, and gone, is added back", settled(nothingStaged(), "remove", "x", [], true), staged(["x"])],
    ["a remove undone, and still there, is nothing", settled(nothingStaged(), "remove", "x", ["x"], true), staged()],
    ["an add gone from what is staged, with no click, is kept", settled(nothingStaged(), "add", "x", ["x"]), staged()],
    ["a remove gone from what is staged, with no click, is sent again", settled(nothingStaged(), "remove", "x", ["x"]), staged([], ["x"])],
    ["a different choice goes along with the undo", settled(staged(["y"]), "add", "x", ["x"], false), staged(["y"], ["x"])],
  ] as const) {
    it(what, () => expect(got).toEqual(want));
  }
});
