import { describe, expect, it } from "vitest";
import { isShowcase } from "./authStatus";

// A showcase is a lab rendered without its lab-only surfaces (#3225). Only a
// lab reports a presentation, so anything short of a lab saying showcase reads
// as not one: the console never hides a surface on a guess.
describe("isShowcase", () => {
  it("holds only for a lab that reports the showcase presentation", () => {
    expect(isShowcase({ lab: true, presentation: "showcase" })).toBe(true);
    expect(isShowcase({ lab: true, presentation: "lab" })).toBe(false);
    expect(isShowcase({ lab: true })).toBe(false);
  });
  it("never holds for a server that is not a lab, or a status not read", () => {
    expect(isShowcase({ lab: false, presentation: "showcase" })).toBe(false);
    expect(isShowcase({ lab: false })).toBe(false);
    expect(isShowcase(undefined)).toBe(false);
  });
});
