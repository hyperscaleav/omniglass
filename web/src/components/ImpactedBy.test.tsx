import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, screen } from "@solidjs/testing-library";
import { Router, Route } from "@solidjs/router";
import ImpactedBy from "./ImpactedBy";

// An impacted owner names the upstream outage behind it (#3102), linked; a
// root the reader cannot open is said without a name; an own outage adds
// nothing.
function mount(health: Parameters<typeof ImpactedBy>[0]["health"]) {
  render(() => (
    <Router>
      <Route path="*" component={() => <ImpactedBy health={health} />} />
    </Router>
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
  it("adds nothing to an own outage", () => {
    mount({ health: "outage", cause: "own", root_alarm: { id: "a", component: "switch-1", component_id: "c-sw", message: "down" } });
    expect(screen.queryByTestId("impacted-by")).toBeNull();
  });
});
