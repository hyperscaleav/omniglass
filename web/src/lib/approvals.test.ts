import { describe, it, expect } from "vitest";
import { canTick, decisionWords, kindLabel, needsWords, refusals, type Approval, type Decision } from "./approvals";

const base = {
  id: "a-1",
  kind: "relationship_proposal",
  state: "waiting",
  summary: "Switch 1 connects Camera 1",
  can_approve: true,
  requires: [],
} as unknown as Approval;

describe("approvals", () => {
  it("ticks only a waiting row the server says the reader may decide", () => {
    expect(canTick(base)).toBe(true);
    expect(canTick({ ...base, can_approve: false })).toBe(false);
    expect(canTick({ ...base, state: "approved" })).toBe(false);
  });

  it("says what a reader lacks, one phrase for each missing permission and every name in it", () => {
    const a = {
      ...base,
      can_approve: false,
      requires: [
        { permission: "component:update", held: true, subject: { name: "cam-1", label: "Camera 1" } },
        { permission: "component:update", held: false, subject: { name: "sw-1", label: "Switch 1" } },
        { permission: "system:update", held: false, subject: { name: "hq" } },
      ],
    } as unknown as Approval;
    expect(needsWords(a)).toBe("You need update access to Switch 1 and hq");
    const two = { ...a, requires: [{ permission: "component:update", held: false, subject: { name: "a" } }, { permission: "component:update", held: false, subject: { name: "b" } }, { permission: "component:update", held: false, subject: { name: "c" } }] } as unknown as Approval;
    expect(needsWords(two)).toBe("You need update access to a, b and c");
    expect(needsWords(base)).toBe("");
  });

  it("sums up a decision in plain words and keeps only the refusals", () => {
    const d = { approved: 2, rejected: 0, refused: 1, decided: 2, results: [{ id: "1", result: "approved" }, { id: "2", result: "refused", reason: "Not found" }] } as unknown as Decision;
    expect(decisionWords(d)).toBe("2 approved, 1 refused");
    expect(refusals(d).map((r) => r.reason)).toEqual(["Not found"]);
    expect(decisionWords({ approved: 0, rejected: 0, refused: 0, decided: 0, results: [] } as unknown as Decision)).toBe("Nothing was decided");
  });

  it("names a kind the console does not know by its own word", () => {
    expect(kindLabel("relationship_proposal")).toBe("Relationship");
    expect(kindLabel("firmware_update")).toBe("firmware update");
  });
});
