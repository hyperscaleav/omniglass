import { describe, expect, it } from "vitest";
import { draftMember, memberChips, noMemberDraft, planMembershipChanges, shownPrimary, type Member, type MemberClick, type MemberDraft } from "./members";

// Every order of taking a system off, putting it back, making it primary and
// taking an add back (#4397): what the form shows is what Save sends. These are
// the functions the field draws with and the Save sends with.

const STORED = ["a", "b"]; // a is the stored primary; e is not stored.
const members = STORED.map((s, i) => ({ system_id: s, system: s, primary: i === 0 }) as Member);
const clicks: MemberClick[] = ["a", "b", "e"].flatMap((system) => (["remove", "unadd", "add", "primary"] as const).map((click) => ({ click, system })));

const shown = (d: MemberDraft) => {
  const chips = memberChips(STORED, d.removed, d.added);
  return { ids: chips.map((c) => c.id), chips, primary: shownPrimary(chips, d.primary, "a") };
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
    if (s.op === "add") held.push(s.system);
    if (s.op === "setPrimary") primary = s.system;
    if (s.op === "remove") held = held.filter((h) => h !== s.system);
  }
  return { held, primary, steps };
}

function check(d: MemberDraft, path: string) {
  const s = shown(d);
  expect(new Set(s.ids).size, `${path}: a system shows twice`).toBe(s.ids.length);
  const got = saved(d);
  expect([...got.held].sort(), `${path}: Save stores what shows`).toEqual([...s.ids].sort());
  if (s.primary) expect(got.primary, `${path}: Save stores the primary that shows`).toBe(s.primary);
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
        if (c.click === "remove" && shown(d).primary === c.system) kept.add(c.system);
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
});
