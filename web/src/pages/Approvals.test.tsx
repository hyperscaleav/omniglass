import { describe, it, expect } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import Approvals from "./Approvals";
import { type Me } from "../lib/auth";
import type { ApprovalBody } from "../api/api.gen";
import { serve, type Table } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";
import { uuidFor } from "../lib/testids";
import { pickTree } from "../components/TreeSelect.testkit";

freezeClock();

// The approvals page (#3754). A fake API answers the list and the two decisions;
// a test changes what they answer.
const editor: Me = { user: { id: "u-1", kind: "person" }, person: { username: "ada" }, permissions: ["*:read", "component:update"], grants: [] };

function item(id: string, over: Partial<ApprovalBody> = {}): ApprovalBody {
  return {
    id,
    kind: "relationship_proposal",
    state: "waiting",
    summary: `Switch 1 connects Camera ${id} on port ge${id}`,
    can_approve: true,
    permission: "component:update",
    proposed_at: ago(3_600_000),
    location: { id: uuidFor("loc-boise"), name: "boise", label: "Boise" },
    subjects: [
      { id: uuidFor("cmp-sw"), kind: "component", name: "sw-1", label: "Switch 1", role: "upstream" },
      { id: `c-${id}`, kind: "component", name: `cam-${id}`, label: `Camera ${id}`, role: "downstream" },
    ],
    requires: [
      { permission: "component:update", held: true, subject: { id: `c-${id}`, kind: "component", name: `cam-${id}`, role: "downstream" } },
    ],
    evidence: [{ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: `cam-${id}`, port: `ge${id}` }],
    details: {},
    ...over,
  } as ApprovalBody;
}

const list = (items: ApprovalBody[], over: Record<string, unknown> = {}) => () => ({ items, hidden: 0, waiting: items.filter((i) => i.state === "waiting").length, more: false, ...over });

async function mount(routes: Table, me: Me = editor) {
  const server = serve({ "/auth/me": me, "/location-types": { location_types: [] }, "/locations": { locations: [{ id: uuidFor("loc-boise"), name: "boise", label: "Boise", location_type: "site" }] }, ...routes });
  window.history.pushState({}, "", "/approvals");
  renderRoutes([{ path: "/approvals", component: Approvals }]);
  await server.settle();
  return server;
}

const done = (verb: "approved" | "rejected", id: string) => ({ id, result: verb });

describe("Approvals", () => {
  it("lists what waits, with its sentence, location, time and evidence", async () => {
    await mount({ "/approvals": list([item("1"), item("2")]) });
    const row = within(await screen.findByTestId("approval-1"));
    expect(row.getByText("Switch 1 connects Camera 1 on port ge1")).toBeTruthy();
    expect(row.getByTestId("approval-location").textContent).toBe("Boise");
    expect(row.getByText(/Proposed/)).toBeTruthy();
    expect(row.getByText(/names itself cam-1/)).toBeTruthy();
    expect(row.getByRole("checkbox", { name: /Tick: Switch 1 connects Camera 1/ })).toBeTruthy();
  });

  it("names the unset kind filter All kinds, not a bare placeholder", async () => {
    await mount({ "/approvals": list([item("1")]) });
    await screen.findByTestId("approval-1");
    const kind = within(screen.getByTestId("approvals-kind"));
    expect(kind.getByText("All kinds")).toBeTruthy();
    expect(kind.queryByText(/Select/)).toBeNull();
  });

  it("gives a row the reader may not decide no tick box and says what it needs", async () => {
    const locked = item("3", {
      can_approve: false,
      requires: [{ permission: "component:update", held: false, subject: { id: uuidFor("cmp-sw"), kind: "component", name: "sw-1", label: "Switch 1", role: "upstream" } }],
    });
    await mount({ "/approvals": list([item("1"), locked]) });
    const row = within(await screen.findByTestId("approval-3"));
    expect(row.queryByRole("checkbox")).toBeNull();
    expect(row.getByTestId("approval-needs").textContent).toBe("You need update access to Switch 1");
    expect(within(screen.getByTestId("approval-1")).getByRole("checkbox")).toBeTruthy();
  });

  it("approves every ticked row in one call", async () => {
    let items = [item("1"), item("2"), item("3")];
    const server = await mount({
      "/approvals": () => ({ items, hidden: 0, waiting: items.length, more: false }),
      "POST /approvals:approve": () => {
        items = [item("3")];
        return { results: [done("approved", "1"), done("approved", "2")], decided: 2, approved: 2, rejected: 0, refused: 0 };
      },
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: Switch 1 connects Camera 1 / }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Tick: Switch 1 connects Camera 2 / }));
    expect(screen.getByTestId("approvals-ticked").textContent).toBe("2 ticked");
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await waitFor(() => expect(screen.getByTestId("approvals-outcome").textContent).toContain("2 approved."));
    expect(server.callsTo("POST", "/approvals:approve").map((c) => c.body)).toEqual([{ ids: ["1", "2"] }]);
    await waitFor(() => expect(screen.queryByTestId("approval-1")).toBeNull());
    expect(screen.getByTestId("approval-3")).toBeTruthy();
  });

  it("rejects the ticked rows", async () => {
    const server = await mount({
      "/approvals": list([item("1")]),
      "POST /approvals:reject": () => ({ results: [done("rejected", "1")], decided: 1, approved: 0, rejected: 1, refused: 0 }),
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: Switch 1/ }));
    fireEvent.click(screen.getByRole("button", { name: "Reject" }));
    await waitFor(() => expect(screen.getByTestId("approvals-outcome").textContent).toContain("1 rejected."));
    expect(server.callsTo("POST", "/approvals:reject")).toHaveLength(1);
  });

  it("says how many were decided and names each refusal with its reason", async () => {
    await mount({
      "/approvals": list([item("1"), item("2")]),
      "POST /approvals:approve": () => ({
        results: [done("approved", "1"), { id: "2", result: "refused", reason: "You need update access to Switch 1" }],
        decided: 1,
        approved: 1,
        rejected: 0,
        refused: 1,
      }),
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: Switch 1 connects Camera 1 / }));
    fireEvent.click(screen.getByRole("checkbox", { name: /Tick: Switch 1 connects Camera 2 / }));
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    const out = await screen.findByTestId("approvals-outcome");
    expect(out.textContent).toContain("1 approved, 1 refused.");
    const refusals = within(out).getAllByTestId("approvals-refusal");
    expect(refusals).toHaveLength(1);
    expect(refusals[0].textContent).toBe("Switch 1 connects Camera 2 on port ge2: You need update access to Switch 1");
  });

  it("asks for the state, kind and location a reader picks", async () => {
    const server = await mount({ "/approvals": list([item("1")]) });
    await screen.findByTestId("approval-1");
    await pickTree(within(screen.getByRole("group", { name: "Location" })).getByRole("button"), 1);
    await server.settle();
    fireEvent.click(screen.getByRole("radio", { name: "Rejected" }));
    await server.settle();
    const last = server.callsTo("GET", "/approvals").at(-1)!;
    const q = new URLSearchParams(last.query);
    expect(q.get("location")).toBe("boise");
    expect(q.get("state")).toBe("rejected");
  });

  it("pages with Next and Previous only when there is more than one page", async () => {
    const server = await mount({ "/approvals": (req: { query: URLSearchParams }) => ({ items: [item(req.query.get("offset") === "0" ? "1" : "2")], hidden: 0, waiting: 2, more: req.query.get("offset") === "0" }) });
    await screen.findByTestId("approval-1");
    expect(screen.queryByRole("button", { name: "Previous" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    await screen.findByTestId("approval-2");
    expect(server.callsTo("GET", "/approvals").at(-1)!.query).toContain("offset=50");
    expect((screen.getByRole("button", { name: "Next" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("draws no paging for a single page", async () => {
    await mount({ "/approvals": list([item("1")]) });
    await screen.findByTestId("approval-1");
    expect(screen.queryByRole("button", { name: "Next" })).toBeNull();
  });

  it("clears the last decision's summary when a filter changes", async () => {
    await mount({
      "/approvals": list([item("1")]),
      "POST /approvals:approve": () => ({ results: [done("approved", "1")], decided: 1, approved: 1, rejected: 0, refused: 0 }),
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: Switch 1/ }));
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await screen.findByTestId("approvals-outcome");
    fireEvent.click(screen.getByRole("radio", { name: "Rejected" }));
    await waitFor(() => expect(screen.queryByTestId("approvals-outcome")).toBeNull());
  });

  it("offers no tick-all box when no row can be decided", async () => {
    await mount({ "/approvals": list([item("1", { can_approve: false })]) });
    await screen.findByTestId("approval-1");
    expect(screen.queryByRole("checkbox")).toBeNull();
  });

  it("steps back a page when deciding everything on the last page leaves it empty", async () => {
    let second = [item("2")];
    const server = await mount({
      "/approvals": (req: { query: URLSearchParams }) => {
        const off = req.query.get("offset");
        return off === "0" ? { items: [item("1")], hidden: 0, waiting: 1 + second.length, more: second.length > 0 } : { items: second, hidden: 0, waiting: 1 + second.length, more: false };
      },
      "POST /approvals:approve": () => {
        second = [];
        return { results: [done("approved", "2")], decided: 1, approved: 1, rejected: 0, refused: 0 };
      },
    });
    await screen.findByTestId("approval-1");
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: .*Camera 2/ }));
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await screen.findByTestId("approval-1");
    expect(screen.queryByTestId("approvals-empty")).toBeNull();
    expect(new URLSearchParams(server.callsTo("GET", "/approvals").at(-1)!.query).get("offset")).toBe("0");
  });

  it("clears the ticks when the page changes, so a decision holds only what is on screen", async () => {
    const server = await mount({
      "/approvals": (req: { query: URLSearchParams }) => ({ items: [item(req.query.get("offset") === "0" ? "1" : "2")], hidden: 0, waiting: 2, more: req.query.get("offset") === "0" }),
      "POST /approvals:approve": () => ({ results: [done("approved", "2")], decided: 1, approved: 1, rejected: 0, refused: 0 }),
    });
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: Switch 1/ }));
    fireEvent.click(screen.getByRole("button", { name: "Next" }));
    fireEvent.click(await screen.findByRole("checkbox", { name: /Tick: .*Camera 2/ }));
    fireEvent.click(screen.getByRole("button", { name: "Approve" }));
    await screen.findByTestId("approvals-outcome");
    expect(server.callsTo("POST", "/approvals:approve").map((c) => c.body)).toEqual([{ ids: ["2"] }]);
  });

  it("draws no Approve or Reject where the reader can decide nothing", async () => {
    await mount({ "/approvals": list([item("1", { can_approve: false })]) });
    await screen.findByTestId("approval-1");
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Reject" })).toBeNull();
  });

  it("teaches in one line when nothing waits", async () => {
    await mount({ "/approvals": list([]) });
    expect((await screen.findByTestId("approvals-empty")).textContent).toContain("Nothing is waiting");
  });
});
