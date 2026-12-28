import { describe, it, expect } from "vitest";
import { render } from "@solidjs/web";
import SubjectIcon from "./SubjectIcon";
import { iconByName } from "./icons";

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

  it("takes its parent's color when asked, and its own otherwise (#4056)", () => {
    const host = document.createElement("div");
    render(() => <SubjectIcon kind="system" color="inherit" />, host);
    expect((host.querySelector("[data-subject]") as HTMLElement).style.color).toBe("");
    expect((mount("system").querySelector("[data-subject]") as HTMLElement).style.color).toContain("--og-subject-system");
  });

  it("is labelled Component for a component", () => {
    const el = mount("component").querySelector("[role=img]")!;
    expect(el.getAttribute("aria-label")).toBe("Component");
  });

  it("draws a different shape for each kind, so color is not the only cue", () => {
    expect(mount("system").innerHTML).not.toBe(mount("component").innerHTML);
  });

  // A type icon is chosen per component, place or system type, so the system
  // mark must be none of them: a Dante card drawn with the system mark would
  // read as a system (#3745).
  it("marks a system with a drawing no type icon uses", () => {
    const system = mount("system").querySelector("svg")!.innerHTML;
    for (const [name, Glyph] of Object.entries(iconByName)) {
      const host = document.createElement("div");
      render(() => <Glyph />, host);
      expect(host.querySelector("svg")!.innerHTML, name).not.toBe(system);
    }
  });
});
