import { describe, it, expect } from "vitest";
import { createSignal, flush } from "solid-js";
import { renderRoot } from "../testing/render";
import { changedKeys, followServer, landedFields, readFields, type Units , typedSince } from "./follow_server";

type F = { a: string; b: string };
const start: F = { a: "a0", b: "b0" };

// A form and the server it saves to. A save sends the fields that differ from
// their base; its answer lands, is refused, or is lost after the server took it.
function world(units: Units<F> = []) {
  let base = start, draft = start, server = start;
  const sent: Partial<F>[] = [];
  return {
    type: (k: keyof F, v: string) => void (draft = { ...draft, [k]: v }),
    other: (k: keyof F, v: string) => void (server = { ...server, [k]: v }),
    read: () => void ({ base, draft } = readFields(base, draft, server, units)),
    save: (answer: "landed" | "refused" | "lost" = "landed", during: () => void = () => {}) => {
      const at = draft;
      const body = Object.fromEntries(changedKeys(base, at, units).map((k) => [k, at[k]])) as Partial<F>;
      sent.push(body);
      during();
      if (answer !== "refused") server = { ...server, ...body };
      if (answer === "landed") base = landedFields(base, at, changedKeys(base, at, units));
    },
    sent,
    draft: () => draft,
    server: () => server,
  };
}
type World = ReturnType<typeof world>;

const table: [string, (w: World) => void, Partial<F>[], F, F?][] = [
  // name, what happens, what each save sends, what the form shows, what is stored
  ["typed before a save", (w) => { w.type("a", "me"); w.save(); }, [{ a: "me" }], { a: "me", b: "b0" }],
  ["typed during a save", (w) => { w.type("a", "me"); w.save("landed", () => w.type("a", "more")); w.read(); w.save(); }, [{ a: "me" }, { a: "more" }], { a: "more", b: "b0" }],
  ["another field typed during a save", (w) => { w.type("a", "me"); w.save("landed", () => w.type("b", "mine")); w.read(); w.save(); }, [{ a: "me" }, { b: "mine" }], { a: "me", b: "mine" }],
  ["typed after a save", (w) => { w.type("a", "me"); w.save(); w.read(); w.type("a", "later"); w.save(); }, [{ a: "me" }, { a: "later" }], { a: "later", b: "b0" }],
  ["emptied during a save", (w) => { w.type("a", "me"); w.save("landed", () => w.type("a", "")); w.read(); w.save(); }, [{ a: "me" }, { a: "" }], { a: "", b: "b0" }],
  ["put back before a save", (w) => { w.type("a", "me"); w.type("a", "a0"); w.other("a", "them"); w.save(); }, [{}], { a: "a0", b: "b0" }, { a: "them", b: "b0" }],
  ["put back after a half save, someone else changed it", (w) => { w.other("b", "them"); w.type("a", "me"); w.save("landed", () => w.type("b", "mine")); w.type("b", "b0"); w.save(); }, [{ a: "me" }, {}], { a: "me", b: "b0" }, { a: "me", b: "them" }],
  ["put back after a half save and a read", (w) => { w.type("a", "me"); w.save("landed", () => w.type("b", "mine")); w.other("b", "them"); w.read(); w.type("b", "b0"); w.save(); }, [{ a: "me" }, {}], { a: "me", b: "b0" }, { a: "me", b: "them" }],
  ["someone else changed the same field", (w) => { w.type("a", "me"); w.other("a", "them"); w.read(); w.save(); }, [{ a: "me" }], { a: "me", b: "b0" }],
  ["someone else changed another field", (w) => { w.type("a", "me"); w.other("b", "them"); w.read(); w.save(); }, [{ a: "me" }], { a: "me", b: "them" }],
  ["someone else changed a saved field, then Save again", (w) => { w.type("a", "me"); w.save(); w.other("a", "them"); w.read(); w.save(); }, [{ a: "me" }, {}], { a: "them", b: "b0" }],
  ["the same, with no read between", (w) => { w.type("a", "me"); w.save(); w.other("a", "them"); w.save(); }, [{ a: "me" }, {}], { a: "me", b: "b0" }, { a: "them", b: "b0" }],
  ["refused, then again", (w) => { w.type("a", "me"); w.save("refused"); w.read(); w.save(); }, [{ a: "me" }, { a: "me" }], { a: "me", b: "b0" }],
  ["the second save refused", (w) => { w.type("a", "me"); w.save(); w.type("b", "mine"); w.save("refused"); w.read(); w.save(); }, [{ a: "me" }, { b: "mine" }, { b: "mine" }], { a: "me", b: "mine" }],
  ["refused, with typing during it", (w) => { w.type("a", "me"); w.save("refused", () => w.type("a", "more")); w.read(); w.save(); }, [{ a: "me" }, { a: "more" }], { a: "more", b: "b0" }],
  // The form cannot know a lost write landed until it reads it back.
  ["answer lost, then a read", (w) => { w.type("a", "me"); w.save("lost"); w.read(); w.save(); }, [{ a: "me" }, { a: "me" }], { a: "me", b: "b0" }],
  ["answer lost, with typing during it", (w) => { w.type("a", "me"); w.save("lost", () => w.type("a", "more")); w.read(); w.save(); }, [{ a: "me" }, { a: "more" }], { a: "more", b: "b0" }],
];

// The same, where the two fields are one to the person.
const grouped: typeof table = [
  ["one changed, someone else changed the other, no read", (w) => { w.type("a", "me"); w.other("b", "them"); w.save(); }, [{ a: "me", b: "b0" }], { a: "me", b: "b0" }],
  ["one changed, someone else changed the other, then a read", (w) => { w.type("a", "me"); w.other("b", "them"); w.read(); w.save(); }, [{ a: "me", b: "b0" }], { a: "me", b: "b0" }],
  ["the other one changed", (w) => { w.type("b", "mine"); w.other("a", "them"); w.save(); }, [{ a: "a0", b: "mine" }], { a: "a0", b: "mine" }],
  ["put back", (w) => { w.type("a", "me"); w.type("a", "a0"); w.other("b", "them"); w.save(); }, [{}], { a: "a0", b: "b0" }, { a: "a0", b: "them" }],
  ["landing moves both bases", (w) => { w.type("a", "me"); w.save(); w.other("b", "them"); w.read(); w.save(); }, [{ a: "me", b: "b0" }, {}], { a: "me", b: "them" }],
  ["typed during a save", (w) => { w.type("a", "me"); w.save("landed", () => w.type("b", "mine")); w.read(); w.save(); }, [{ a: "me", b: "b0" }, { a: "me", b: "mine" }], { a: "me", b: "mine" }],
  ["refused, then again", (w) => { w.type("a", "me"); w.save("refused"); w.other("b", "them"); w.read(); w.save(); }, [{ a: "me", b: "b0" }, { a: "me", b: "b0" }], { a: "me", b: "b0" }],
];

describe("the rule for fields that are one to the person", () => {
  for (const [name, run, sends, shows, stored] of grouped) {
    it(name, () => {
      const w = world([{ keys: ["a", "b"], sent: (f) => [f.a, f.b] }]);
      run(w);
      expect(w.sent).toEqual(sends);
      expect(w.draft()).toEqual(shows);
      expect(w.server()).toEqual(stored ?? shows);
    });
  }
});

describe("the rule a form save follows", () => {
  for (const [name, run, sends, shows, stored] of table) {
    it(name, () => {
      const w = world();
      run(w);
      expect(w.sent).toEqual(sends);
      expect(w.draft()).toEqual(shows);
      expect(w.server()).toEqual(stored ?? shows);
    });
  }
});

it("counts a box that would save as its base does as untouched", () => {
  const units: Units<F> = [{ keys: ["a"], sent: (f) => f.a.trim() }];
  const typed = { a: "a0 ", b: "b0" };
  expect(changedKeys(start, typed, units)).toEqual([]);
  expect(readFields(start, typed, { a: "them", b: "b0" }, units).draft.a).toBe("them");
  // Nothing new from the server: the box is left as typed.
  expect(readFields(start, typed, start, units).draft.a).toBe("a0 ");
});

it("reads keys that are one field to the person together", () => {
  const pair: Units<F> = [{ keys: ["a", "b"], sent: (f) => [f.a, f.b] }];
  const server = { a: "them", b: "them" };
  expect(readFields(start, { a: "me", b: "b0" }, server, pair)).toEqual({ base: start, draft: { a: "me", b: "b0" } });
  expect(readFields(start, start, server, pair)).toEqual({ base: server, draft: server });
});

describe("followServer", () => {
  function form(first: F | undefined) {
    const [row, setRow] = createSignal<F | undefined>(first);
    const [draft, setDraft] = createSignal<F | undefined>(first);
    const { result } = renderRoot(() => followServer({ row, fieldsOf: (r: F) => r, draft, load: setDraft }));
    flush();
    const read = (r: F | undefined) => { setRow(r); flush(); };
    const type = (v: F) => { setDraft(v); flush(); };
    return { form: result, draft, read, type };
  }

  it("fills each untouched field from a new read, and leaves a typed one", () => {
    const f = form(start);
    f.type({ a: "me", b: "b0" });
    f.read({ a: "them", b: "them" });
    expect(f.draft()).toEqual({ a: "me", b: "them" });
    expect(f.form.base).toEqual({ a: "a0", b: "them" });
  });

  it("moves the base of only the fields a write sent", () => {
    const f = form(start);
    f.form.landed({ a: "me", b: "mine" }, ["a"]);
    expect(f.form.base).toEqual({ a: "me", b: "b0" });
  });

  it("fills a form that opened before the row was read, and keeps it through a read that has none", () => {
    const f = form(undefined);
    f.read(start);
    f.read(undefined);
    expect(f.draft()).toEqual(start);
    expect(f.form.base).toEqual(start);
  });
});

// What was typed after a save was pressed (#4404).
describe("typedSince", () => {
  const units = [{ keys: ["a" as const], sent: (f: { a: string; b: string }) => f.a.trim() }];
  it.each([
    ["nothing typed", { a: "2", b: "x" }, { a: "2", b: "x" }, false],
    ["typed more", { a: "2", b: "x" }, { a: "3", b: "x" }, true],
    ["typed back to what it was before the save", { a: "2", b: "x" }, { a: "1", b: "x" }, true],
    ["a space that saves the same", { a: "2", b: "x" }, { a: "2 ", b: "x" }, false],
    ["a field a read updated", { a: "2", b: "theirs" }, { a: "2", b: "theirs" }, false],
  ])("%s", (_what, base, now, typed) => {
    expect(typedSince(base, { a: "2", b: "x" }, now, units)).toBe(typed);
  });
});
