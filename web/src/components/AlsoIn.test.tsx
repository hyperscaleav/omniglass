import { describe, it, expect } from "vitest";
import { render, screen, waitFor } from "../testing/render";
import { serve } from "../testing/server";
import AlsoIn from "./AlsoIn";

// The narrow face is a count of the other systems, and the names hold only the
// ones the reader may read (#4100).
describe("AlsoIn", () => {
  it.each([
    ["a reader of everything", ["*:read"], true],
    ["a reader of one location", [], false],
  ])("counts the other systems only for who sees them all: %s", async (_who, fleet, counted) => {
    const server = serve({ "/auth/me": { user: { id: "p", kind: "person" }, permissions: ["*:read"], fleet_permissions: fleet, grants: [] } });
    render(() => <AlsoIn systems={["Annex"]} />);
    await server.settle();
    await waitFor(() => expect(screen.getByText("also in Annex").nextElementSibling!.textContent).toBe(counted ? "+1" : "+"));
  });
});
