import { describe, it, expect } from "vitest";
import { render } from "@solidjs/web";
import SubjectIcon from "./SubjectIcon";

function mount(kind: "system" | "component") {
  const host = document.createElement("div");
  render(() => <SubjectIcon kind={kind} />, host);
  return host;
}

describe("SubjectIcon", () => {
  it("is labelled System for a system", () => {
    const el = mount("system").querySelector("[role=img]")!;
    expect(el.getAttribute("aria-label")).toBe("System");
    expect(el.getAttribute("data-subject")).toBe("system");
  });

  it("is labelled Component for a component", () => {
    const el = mount("component").querySelector("[role=img]")!;
    expect(el.getAttribute("aria-label")).toBe("Component");
  });

  it("draws a different shape for each kind, so color is not the only cue", () => {
    expect(mount("system").innerHTML).not.toBe(mount("component").innerHTML);
  });
});
