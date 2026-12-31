import { describe, expect, it } from "vitest";
import { draftMember, stillDropped, memberOutcome, noMemberDraft, planMembershipChanges, type Member, type MemberClick, type MemberDraft } from "./members";

// Every order of taking a system off, putting it back, making it primary and
// taking an add back (#4397): what the form shows is what Save sends. These are
// the functions the field draws with and the Save sends with.

const STORED = ["a", "b"]; // a is the stored primary; e is not stored.
const members = STORED.map((s, i) => ({ system_id: s, system: s, primary: i === 0 }) as Member);
const clicks: MemberClick[] = ["a", "b", "e"].flatMap((system) => (["remove", "unadd", "add", "primary"] as const).map((click) => ({ click, system })));

const shown = (d: MemberDraft) => {
  const { chips, primary } = memberOutcome(members, d);
  return { ids: chips.map((c) => c.id), chips, primary };
};

// The controls on the screen: X on a chip, Also serves for what has none, and
// Primary system once there are two chips.
function offered(d: MemberDraft, { click, system }: MemberClick): boolean {
  const s = shown(d);
  const chip = s.chips.find((c) => c.id === system);
  if (click === "remove") return !!chip && !chip.staged;
  if (click === "unadd") return !!chip && chip.staged;
  if (click === "add") return !chip;
  return !!chip && s.chips.length > 1 && s.primary !== system;
}

// What the server holds once Save has sent its steps.
function saved(d: MemberDraft) {
  let held = [...STORED];
  let primary = "a";
  const steps = planMembershipChanges(members, d.primary, d.removed, d.added);
  for (const s of steps) {
    // The server: a first membership takes the role, a sole survivor gets it.
    if (s.op === "add") {
      if (!held.length) primary = s.system;
      held.push(s.system);
    }
    if (s.op === "setPrimary") primary = s.system;
    if (s.op === "remove") {
      held = held.filter((h) => h !== s.system);
      if (primary === s.system) primary = held.length === 1 ? held[0] : "";
      else if (!primary && held.length === 1) primary = held[0];
    }
  }
  return { held, primary, steps };
}

function check(d: MemberDraft, path: string) {
  const s = shown(d);
  expect(new Set(s.ids).size, `${path}: a system shows twice`).toBe(s.ids.length);
  const got = saved(d);
  expect([...got.held].sort(), `${path}: Save stores what shows`).toEqual([...s.ids].sort());
  expect(got.primary, `${path}: Save stores the primary that shows`).toBe(s.primary);
  if (s.primary === "a" && [...s.ids].sort().join() === "a,b") expect(got.steps, `${path}: nothing changed, nothing sent`).toEqual([]);
}

describe("what a component's systems field shows is what Save sends (#4397)", () => {
  it("holds for every order of clicks, five deep", () => {
    let paths = 0;
    // `lost` holds the systems taken off while they were primary.
    const walk = (d: MemberDraft, path: string, lost: ReadonlySet<string>, depth: number) => {
      check(d, path);
      paths++;
      if (depth === 5) return;
      for (const c of clicks) {
        if (!offered(d, c)) continue;
        const step = `${path} ${c.click}(${c.system})`;
        const next = draftMember(d, c, new Set(STORED));
        let kept = new Set(lost);
        if (c.click === "primary") kept = new Set();
        // It had the role: chosen, or stored. One the server would only hand it
        // by default is not kept for it.
        if ((c.click === "remove" || c.click === "unadd") && shown(d).primary === c.system && (d.primary === c.system || c.system === "a")) kept.add(c.system);
        if (c.click === "add" && kept.has(c.system)) {
          expect(shown(next).primary, `${step}: put back, it is primary again`).toBe(c.system);
          // It holds the role now: a system that only had it by default does
          // not take it back from the one chosen.
          kept = new Set();
        }
        walk(next, step, kept, depth + 1);
      }
    };
    walk(noMemberDraft(), "", new Set(), 0);
    expect(paths).toBeGreaterThan(1000);
  });

  // The cases a single click table does not reach: what is stored is the
  // start, and the draft outlived it.
  const m = (system: string, primary = false) => ({ system_id: system, system, primary }) as Member;
  const draft = (primary?: string, removed: string[] = [], added: string[] = []): MemberDraft => ({ primary, removed: new Set(removed), added: new Set(added) });
  const cases: [string, Member[], MemberDraft, string[], string, string[]][] = [
    ["a choice of a system someone else took away is gone", [m("a", true)], draft("b"), ["a"], "a", ["b"]],
    ["a removal of one already gone is nothing", [m("a", true)], draft(undefined, ["b"]), ["a"], "a", []],
    ["in no system, the first added takes the role", [], draft(undefined, [], ["a", "b"]), ["a", "b"], "a", []],
    ["the one added after the primary is taken off", [m("a", true)], draft(undefined, ["a"], ["b"]), ["b"], "b", []],
    ["two left with none chosen show none", [m("a", true), m("b"), m("c")], draft(undefined, ["a"]), ["b", "c"], "", []],
    ["one left takes it", [m("a", true), m("b")], draft(undefined, ["a"]), ["b"], "b", []],
    ["a chosen one that is being added stays", [m("a", true)], draft("b", [], ["b"]), ["a", "b"], "b", []],
  ];
  it.each(cases)("%s", (_, current, d, chips, primary, gone) => {
    const out = memberOutcome(current, d);
    expect(out.chips.map((c) => c.id)).toEqual(chips);
    expect(out.primary).toBe(primary);
    expect(out.gone.map((g) => g.system)).toEqual(gone);
  });

});

describe("a dropped change is said only while the form differs from it (#4397)", () => {
  const shown = (primary: string, ...ids: string[]) => ({ primary, chips: ids.map((id) => ({ id })) });
  it.each([
    ["primary, another is primary", "primary", shown("a", "a", "b"), true],
    ["primary, none is primary", "primary", shown("", "a", "b"), true],
    ["primary, its system is gone", "primary", shown("a", "a"), true],
    ["primary, it is primary", "primary", shown("b", "a", "b"), false],
    ["removal, the system still shows", "removal", shown("a", "a", "b"), true],
    ["removal, it shows as primary", "removal", shown("b", "b"), true],
    ["removal, it no longer shows", "removal", shown("a", "a"), false],
  ] as const)("%s", (_, change, now, said) => {
    expect(stillDropped([{ change, system: "b" }], now).length).toBe(said ? 1 : 0);
  });
});
