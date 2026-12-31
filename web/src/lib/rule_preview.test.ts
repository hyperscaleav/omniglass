import { describe, it, expect } from "vitest";
import { fromCalcPreview, fromEventPreview, fromSystemEventPreview, windowWords, type PreviewAnswer } from "./rule_preview";
import type { PreviewEventOwnerBody, PreviewEventRuleOutputBody, PreviewSystemEventRuleOutputBody } from "../api/api.gen";
import type { CalcPreview } from "./calc_rules";

const env = { owners_judged: 4, owners_total: 4, owner_cap: 200, truncated: false };
const owner = (name: string, o: Partial<PreviewEventOwnerBody> = {}): PreviewEventOwnerBody => ({
  owner: name, owner_id: `id-${name}`, evaluated: true, transitions: [], in_force: [], state_unknown: [], ...o,
});
const event = (owners: PreviewEventOwnerBody[], e: Partial<PreviewEventRuleOutputBody> = {}): PreviewEventRuleOutputBody => ({ ...env, owners, ...e });
const ctx = { reads: "Temperature", all: true };

describe("windowWords", () => {
  it("says a Go duration the way an operator does", () => {
    expect(windowWords("24h0m0s")).toBe("24h");
    expect(windowWords("90m0s")).toBe("90m");
    expect(windowWords("")).toBe("the window");
  });
});

// Every rule kind's preview answers in one shape (#3329): owner rows, what
// each would do, evaluated of total, the cap, truncated. These hold the three
// kinds' adapters to it.
describe("one answer for every rule kind", () => {
  it("an event rule: each component, what it would have done over the day, its transitions and series in force", () => {
    const a = fromEventPreview(event([
      owner("Display 1", { transitions: [{ kind: "fire", at: "2026-11-22T10:00:00Z" }, { kind: "clear", at: "2026-11-22T11:00:00Z" }] }),
      owner("Display 7", { transitions: [{ kind: "fire", at: "2026-11-22T12:00:00Z", instance: "hdmi-1" }], in_force: [{ instance: "hdmi-1", since: "2026-11-22T12:00:00Z" }] }),
      owner("Display 9"),
    ]), ctx);
    expect(a.summary).toBe("Evaluated 4 components over the last 24h: it would have fired or be in force on 2.");
    expect(a.owners.map((o) => [o.owner, o.outcome, o.tone])).toEqual([
      ["Display 1", "would have fired once, cleared once", "fire"],
      ["Display 7", "would have fired once, in force now", "fire"],
      ["Display 9", "would not have fired", "quiet"],
    ]);
    expect(a.owners[0].href).toBe("/components/id-Display 1");
    expect(a.owners[1].lines).toEqual([
      { badge: "in force", tone: "fire", text: "Temperature hdmi-1", at: "2026-11-22T12:00:00Z" },
      { badge: "fire", tone: "fire", text: "Temperature hdmi-1", at: "2026-11-22T12:00:00Z" },
    ]);
  });

  it("an event rule: a series in force since before the window, one that started unknown, one cut short", () => {
    const a = fromEventPreview(event([
      owner("Display 3", { in_force: [{}] }),
      owner("Display 2", { state_unknown: [{}], evaluated: false }),
    ]), ctx);
    expect(a.owners[0].outcome).toBe("in force since before the window");
    expect(a.owners[0].lines[0]).toEqual({ badge: "in force", tone: "fire", text: "Temperature, since before the window" });
    expect(a.owners[1].partial).toBe(true);
    expect(a.owners[1].lines).toEqual([{ tone: "quiet", family: "unknown-start", text: "Temperature started unknown: no sample in the week before the window, so its first reading set its state and counted no firing" }]);
  });

  it("an event rule: a note many rows share shows once under the totals, and a row keeps only its own", () => {
    const a = fromEventPreview(event([
      owner("Display 1", { state_unknown: [{}] }),
      owner("Display 2", { state_unknown: [{ instance: "a" }, { instance: "b" }] }),
      owner("Display 3", { in_force: [{}] }),
    ]), ctx);
    expect(a.shared).toEqual(["3 series had no sample before the window, so their first reading set their state."]);
    for (const o of a.owners) expect(o.lines.some((l) => l.text.includes("started unknown"))).toBe(false);
    expect(a.owners.find((o) => o.owner === "Display 3")!.lines).toEqual([{ badge: "in force", tone: "fire", text: "Temperature, since before the window" }]);
    // One row's note is particular to it: it stays on the row.
    const one = fromEventPreview(event([owner("Display 1", { state_unknown: [{}] }), owner("Display 2")]), ctx);
    expect(one.shared).toEqual([]);
    expect(one.owners.find((o) => o.owner === "Display 1")!.lines[0].text).toContain("started unknown");
  });

  it("a system event rule: bound on every row is said once, and an unbound row among bound ones keeps its note", () => {
    const sys = (owner: string, bound: boolean) => ({ owner, owner_id: owner, bound, fills: [{ applies: true, would: "hold", slots: [] }] });
    const r = (owners: unknown[]) => ({ ...env, owners_total: owners.length, owners_judged: owners.length, owners } as unknown as PreviewSystemEventRuleOutputBody);
    const all = fromSystemEventPreview(r([sys("a", true), sys("b", true), sys("c", true)]), { atPoint: false, all: true });
    expect(all.shared).toEqual(["Bound on each system shown."]);
    expect(all.owners.every((o) => o.note === undefined)).toBe(true);
    const none = fromSystemEventPreview(r([sys("a", false), sys("b", false)]), { atPoint: true, all: true });
    expect(none.shared).toEqual(["Bound on none of them: each reads the rule's own fields."]);
    expect(none.owners.every((o) => o.note === undefined)).toBe(true);
    const mixed = fromSystemEventPreview(r([sys("a", true), sys("b", false), sys("c", true)]), { atPoint: true, all: true });
    expect(mixed.shared).toEqual([]);
    expect(mixed.owners.map((o) => o.note)).toEqual([undefined, "not bound here: the rule's own fields", undefined]);
  });

  it("an event rule: the quiet outcome many rows share is left to the summary, not badged on each", () => {
    const a = fromEventPreview(event([owner("Display 1", { transitions: [{ kind: "fire", at: "2026-11-22T10:00:00Z" }] }), owner("Display 2"), owner("Display 3")]), ctx);
    expect(a.owners.map((o) => [o.owner, o.outcome])).toEqual([["Display 1", "would have fired once"], ["Display 2", ""], ["Display 3", ""]]);
  });

  it("an event rule: a typed sustain is named as not applied, and nothing reached says so", () => {
    expect(fromEventPreview(event([]), { ...ctx, fireSustain: "30s" }).notes).toEqual([
      "You asked for it to hold for at least 30s before firing. The preview cannot apply that: it evaluates each sample alone, so a reading that passed within 30s would still show here as a firing. Read the counts as the most it would have done.",
    ]);
    expect(fromEventPreview(event([]), { ...ctx, clearSustain: "1m" }).notes[0]).toContain("clearing");
    expect(fromEventPreview(event([]), { ...ctx, fireSustain: "0s" }).notes).toEqual([]);
    const none = fromEventPreview(event([], { owners_total: 0, owners_judged: 0 }), ctx);
    expect(none.summary).toBe("No component it reaches holds Temperature, so there is nothing to evaluate it against.");
  });

  // A preview reaches only what the reader may read, so an empty one does not
  // say what is true past that (#4137).
  it("claims only what the reader sees when nothing is reached", () => {
    expect(fromEventPreview(event([], { owners_total: 0, owners_judged: 0 }), { ...ctx, all: false }).summary).toBe("No component you can see that it reaches holds Temperature, so there is nothing to evaluate it against.");
    const none = { ...env, owners: [], owners_total: 0 } as unknown as PreviewSystemEventRuleOutputBody;
    expect(fromSystemEventPreview(none, { atPoint: false, all: false }).summary).toBe("It is bound nowhere you can read. Pick a standard or system to preview it there.");
  });

  it("puts the components where it would act before the quiet ones", () => {
    const a = fromEventPreview(event([owner("Quiet 1"), owner("Firing", { transitions: [{ kind: "fire", at: "2026-11-22T10:00:00Z" }] }), owner("Quiet 2")]), ctx);
    expect(a.owners.map((o) => o.owner)).toEqual(["Firing", "Quiet 1", "Quiet 2"]);
  });

  it("a cap that bit names how far it got", () => {
    const a = fromEventPreview(event([owner("Display 1")], { truncated: true, owners_judged: 2, owners_total: 4 }), ctx);
    expect(a.cap).toBe("Evaluated 2 of 4 components: the rest are past the preview's cap of 200 components or the samples it reads.");
    expect(fromEventPreview(event([owner("Display 1")]), ctx).cap).toBeNull();
  });

  it("a system event rule: each system, bound or not, each fill's verdict and readings", () => {
    const r = {
      ...env, owners_total: 2, owners_judged: 2, owners: [
        { owner: "hq-huddle-1", owner_id: "s1", bound: true, fills: [
          { applies: true, would: "fire", slots: [{ slot: "display", component: "disp-1", values: { "power-state": "on" } }] },
        ] },
        { owner: "hq-huddle-2", owner_id: "s2", bound: false, error: "slot display is not declared", fills: [] },
      ],
    } as unknown as PreviewSystemEventRuleOutputBody;
    const a = fromSystemEventPreview(r, { atPoint: false, all: true });
    expect(a.summary).toBe("Evaluated 2 systems as they read now.");
    // Among bound rows only the unbound one says so.
    expect(a.owners[0]).toMatchObject({ owner: "hq-huddle-1", href: "/systems/s1", outcome: "would fire", tone: "fire" });
    expect(a.owners[0].note).toBeUndefined();
        // One fill's verdict is the row's: it is said once, on the row.
    // Each reading is its own part, so a long one wraps between readings, never inside one.
    expect(a.owners[0].lines).toEqual([{ tone: "fire", stacked: true, text: "display: disp-1", parts: ["power-state = on"] }]);
    expect(a.owners[1]).toMatchObject({ note: "not bound here: the rule's own fields", outcome: "does not evaluate here", tone: "warn", error: "slot display is not declared" });
    expect(fromSystemEventPreview({ ...r, owners: [], owners_total: 0 }, { atPoint: false, all: true }).summary).toBe("It is bound nowhere you can read, so it evaluates nothing. Pick a standard or system to preview it there.");
    expect(fromSystemEventPreview({ ...r, owners: [], owners_total: 0 }, { atPoint: true, all: true }).summary).toBe("No system there you can read is built to a standard.");
  });

  it("a calc rule: each owner's value, whether it would write, and what it skipped", () => {
    const r = {
      ...env, owners_total: 2, owners_judged: 2, owners: [
        { owner: "hall", owner_id: "s1", owner_kind: "system", value: 21.5, current: 20, differs: true, missing: [], no_members: false, skipped: [{ component: "t-2" }], skipped_hidden: 1, stale: [], stale_hidden: 0 },
        { owner: "lobby", owner_id: "s2", owner_kind: "system", missing: ["temp"], no_members: false, differs: false, skipped: [], skipped_hidden: 0, stale: [], stale_hidden: 0 },
      ],
    } as unknown as CalcPreview;
    const a: PreviewAnswer = fromCalcPreview(r, "system", true);
    expect(a.summary).toBe("Computed on 2 systems as they read now.");
    expect(a.owners[0]).toMatchObject({ href: "/systems/s1", outcome: "would write 21.5", tone: "write" });
    // Each skipped member is its own part, so the list wraps between names.
    expect(a.owners[0].lines).toEqual([{ text: "now 20" }, { tone: "quiet", text: "skipped", parts: ["t-2", "1 member you cannot read"] }]);
    expect(a.owners[1]).toMatchObject({ outcome: "no value of temp", tone: "warn" });
    const many = { ...r, owners: [{ ...r.owners[0], skipped: ["a", "b", "c", "d", "e", "f"].map((component) => ({ component })), skipped_hidden: 0 }] } as unknown as CalcPreview;
    expect(fromCalcPreview(many, "system", true).owners[0].lines[1].parts).toEqual(["a", "b", "c", "d", "and 2 more"]);
    const none = { ...r, owners: [], owners_total: 0 };
    expect(fromCalcPreview(none, "system", true, true).summary).toBe("It is bound nowhere you can read, so it computes nothing. Pick a standard or system to preview it there.");
    expect(fromCalcPreview(none, "component", true).summary).toBe("It reaches no component you can read.");
    // Bound past what the reader sees, it still computes there (#4533).
    expect(fromCalcPreview(none, "system", false, true).summary).toBe("It is bound nowhere you can read. Pick a standard or system to preview it there.");
    expect(fromCalcPreview(none, "component", false, true).summary).toBe("It is bound nowhere you can read. Pick a product or component to preview it there.");
  });
});
