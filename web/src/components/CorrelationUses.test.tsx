import { describe, it, expect } from "vitest";
import { screen, renderRoutes } from "../testing/render";
import CorrelationUses from "./CorrelationUses";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";

// An event rule's page lists the correlation rules that can apply to its alarm
// (#3759), and says which side of each the alarm can be on.
const rule = (label: string, event: string, related: string) => ({
  id: uuidFor(label), name: label.toLowerCase().replaceAll(" ", "-"), label, namespace: "local", official: false, enabled: false,
  event: [{ sample_key: event }], related_event: [{ sample_key: related }],
});

describe("CorrelationUses", () => {
  it("lists each rule once, with the side this value is on", async () => {
    const server = serve({
      "/correlation-rules": {
        correlation_rules: [rule("Under", "link-state", "power-state"), rule("Over", "power-state", "link-state"), rule("Both ways", "link-state", "link-state"), rule("Other", "a", "b")],
      },
    });
    renderRoutes([{ path: "*", component: () => <CorrelationUses sampleKey="link-state" /> }]);
    await server.settle();
    const rows = screen.getAllByRole("listitem").map((li) => li.textContent);
    expect(rows).toEqual(["Caused byUnderoff", "Can causeOveroff", "BothBoth waysoff"]);
  });
});
