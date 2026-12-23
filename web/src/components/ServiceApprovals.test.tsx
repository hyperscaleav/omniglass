import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "../testing/render";
import ServiceApprovals from "./ServiceApprovals";
import { uuidFor } from "../lib/testids";
import { serve, type Req } from "../testing/server";

// ServiceApprovals: what waits for an approver on one service's records, on its
// own page (#3889).

const PLATFORM = uuidFor("ucc-platform");
const first = {
  id: "first_match~1", kind: "first_match", subject: { kind: "record", name: "dev-9", key: "ucc-device-id" }, matched_on: { field: "Serial number", value: "SN9", components: [] },
  choices: [{ kind: "component", id: uuidFor("codec-1"), name: "codec-1", label: "Codec 1" }], found: 1, can_approve: true, permission: "component:update", proposed_at: new Date().toISOString(),
};
const unmatched = { relationship_type: "manages", key: "ucc-device-id", value: "dev-9", count: 1, first_heard_at: first.proposed_at, last_heard_at: first.proposed_at, keys_carried: [] };

async function mount(opts: { reports?: boolean; canUpdate?: boolean; unmatched?: boolean } = {}) {
  let done = false;
  const server = serve({
    "/components/{name}/unmatched": () => ({ component: PLATFORM, records: opts.unmatched && !done ? [unmatched] : [] }),
    "/components": { components: [] }, "/systems": { systems: [] }, "/locations": { locations: [] },
    "/approvals": (req: Req) => ({ approvals: !done && req.query.get("upstream") === PLATFORM ? [first] : [] }),
    "POST /approvals:approve": () => ((done = true), { results: [{ id: first.id, outcome: "approved" }] }),
  });
  render(() => <ServiceApprovals id={PLATFORM} reports={opts.reports ?? false} canUpdate={opts.canUpdate ?? true} />);
  await server.settle();
  return server;
}

describe("ServiceApprovals", () => {
  afterEach(cleanup);

  it("lists what waits on a new service, whose records are all unmatched, and still says what was approved once none are", async () => {
    const server = await mount({ unmatched: true });
    const list = await screen.findByTestId("approvals-list");
    expect(within(list).getByText("Waiting for approval")).toBeTruthy();
    expect(within(list).getByText("SN9")).toBeTruthy();
    const before = server.callsTo("GET", `/components/${PLATFORM}/unmatched`).length;
    fireEvent.click(within(list).getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(within(list).getByRole("button", { name: /^Approve 1/ }));
    await waitFor(() => expect(screen.queryByTestId("approvals-list")).toBeNull());
    expect(screen.getByTestId("approvals-said").textContent).toContain("1 approved.");
    // What the page's cards read is read again, so the new link shows.
    expect(server.callsTo("GET", `/components/${PLATFORM}/unmatched`).length).toBeGreaterThan(before);
  });

  it("lists what waits on a service whose records are all linked, such as a link move", async () => {
    await mount({ reports: true });
    expect(await screen.findByTestId("approvals-list")).toBeTruthy();
  });

  it("asks for nothing on a component that reports on no other, or for a reader who cannot approve", async () => {
    const quiet = await mount();
    expect(quiet.calls.some((c) => c.path === "/approvals")).toBe(false);
    cleanup();
    const viewer = await mount({ reports: true, unmatched: true, canUpdate: false });
    expect(viewer.calls.some((c) => c.path === "/approvals" || c.path.endsWith("/unmatched"))).toBe(false);
  });
});
