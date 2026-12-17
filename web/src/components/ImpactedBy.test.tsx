import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, screen } from "../testing/render";
import ImpactedBy from "./ImpactedBy";
import { uuidFor } from "../lib/testids";

// An impacted owner names the upstream outage behind it (#3102), linked; a
// root the reader cannot open is said without a name; an own outage adds
// nothing.
function mount(health: Parameters<typeof ImpactedBy>[0]["health"]) {
  render(() => (
    <ImpactedBy health={health} />
  ));
}

describe("ImpactedBy", () => {
  it("reads impacted by the root, linked to its component", () => {
    mount({ health: "outage", cause: "impacted", root_alarm: { id: "a", component: "switch-1", component_id: "c-sw", message: "down" } });
    expect(screen.getByTestId("impacted-by")).toHaveTextContent("impacted by switch-1");
    expect(screen.getByRole("link", { name: "switch-1" })).toHaveAttribute("href", "/components/c-sw");
  });
  it("says an upstream outage when the root is not the reader's to open", () => {
    mount({ health: "outage", cause: "impacted" });
    expect(screen.getByTestId("impacted-by")).toHaveTextContent("impacted by an upstream outage");
  });
  it("reads caused by on a system's own outage, linked", () => {
    mount({ owner_kind: "system", health: "outage", cause: "own", root_alarm: { id: "a", component: "disp-1", component_id: "c-d", message: "" } });
    expect(screen.getByTestId("impacted-by")).toHaveTextContent("caused by disp-1");
    expect(screen.getByRole("link", { name: "disp-1" })).toHaveAttribute("href", "/components/c-d");
  });
  it("links a child system to its system page, never a component's", () => {
    mount({
      owner_kind: "system", health: "outage", cause: "own", root_alarm: { id: uuidFor("al"), component: "", component_id: "", message: "" },
      members: [{ kind: "system", id: uuidFor("half-a"), name: "half-a", health: "outage", outside_slot: false, slot: "half", alarms: [{ id: uuidFor("al"), component: "", component_id: "", system: "half-a", system_id: uuidFor("half-a"), severity: "high", message: "", raised_at: "", acknowledged: false }] }],
    });
    expect(screen.getByRole("link", { name: "half-a" })).toHaveAttribute("href", `/systems/${uuidFor("half-a")}`);
  });
  it("adds nothing to a component's own outage", () => {
    mount({ health: "outage", cause: "own", root_alarm: { id: "a", component: "switch-1", component_id: "c-sw", message: "down" } });
    expect(screen.queryByTestId("impacted-by")).toBeNull();
  });
});
