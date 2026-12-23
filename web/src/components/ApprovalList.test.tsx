import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within, render } from "../testing/render";
import ApprovalList from "./ApprovalList";
import type { Approval } from "../lib/approvals";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req } from "../testing/server";

// ApprovalList: what waits, on the Approvals page and on a service's own page
// (#3889). These drive it as a service's page draws it, with a new platform's
// whole list.

const waits = (n: number): Approval[] =>
  Array.from({ length: n }, (_, i) => ({
    id: `first_match~${i}`, kind: "first_match", subject: { kind: "record", name: `D-${i}`, key: "ucc-device-id" },
    upstream: { kind: "component", id: uuidFor("cloud"), name: "cloud", label: "Cloud" }, matched_on: { field: "Serial number", value: `SN${i}`, components: [] },
    current_hidden: false, choices: [{ kind: "component", id: uuidFor(`bar-${i}`), name: `bar-${i}` }], found: 1, more: false,
    permissions: [], missing: [], can_approve: true, locations: [], proposed_at: new Date().toISOString(),
  }) as Approval);

// The lists the choices' places are read from.
const places = { "/components": { components: [] }, "/systems": { systems: [] }, "/locations": { locations: [] } };

type Items = { items: { id: string }[] };

describe("ApprovalList on a service's page", () => {
  afterEach(cleanup);

  it("opens 25 rows, picks them all, and approves more than one call takes, saying how far it got", async () => {
    const sizes: number[] = [];
    let release = () => {};
    const held = new Promise<void>((r) => { release = r; });
    let decided = 0;
    serve({
      ...places,
      "POST /approvals:approve": async (req: Req) => {
        const { items } = req.body as Items;
        sizes.push(items.length);
        if (sizes.length === 2) await held;
        return { results: items.map((x) => ({ id: x.id, outcome: "approved" })) };
      },
    });
    render(() => <ApprovalList rows={waits(620)} title="Waiting for approval" ofOne onDecided={() => { decided++; }} />);
    expect(screen.getByText("Waiting for approval")).toBeTruthy();
    expect(screen.getByTestId("approvals-count").textContent).toBe("620");
    expect(screen.getAllByTestId(/^approval-first_match-/)).toHaveLength(25);
    // Its own page says whose list it is, so no row repeats it.
    expect(screen.queryByText("Cloud")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show 25 more of 595" }));
    await waitFor(() => expect(screen.getAllByTestId(/^approval-first_match-/)).toHaveLength(50));
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Approve 620/ }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("Approving 620: 500 done so far."));
    release();
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("620 approved."));
    expect(sizes).toEqual([500, 120]);
    await waitFor(() => expect(decided).toBe(1));
  });

  it("says what went through when a later call fails", async () => {
    let calls = 0;
    serve({
      ...places,
      "POST /approvals:approve": (req: Req) =>
        ++calls === 1 ? { results: (req.body as Items).items.map((x) => ({ id: x.id, outcome: "approved" })) } : reply({ status: 500, title: "Internal Server Error", detail: "try later" }, 500),
    });
    render(() => <ApprovalList rows={waits(501)} ofOne />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Approve 501/ }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("500 approved of 501, then it stopped: try later"));
  });

  it("says once what is missing on the service, and on each row what is missing on the thing it links to", async () => {
    serve(places);
    const [mine, ...rest] = waits(2);
    const bar = mine!.choices![0]!;
    const cloud = mine!.upstream!;
    render(() => (
      <ApprovalList
        rows={[
          { ...mine!, can_approve: false, missing: [
            { end: "upstream", permission: "command:issue", on: cloud },
            { end: "downstream", permission: "component:update", on: bar },
            { end: "downstream", permission: "command:issue", on: bar },
          ] },
          ...rest,
        ]}
        ofOne
      />
    ));
    const row = await screen.findByTestId("approval-first_match-D-0");
    expect(within(row).getAllByTestId("approval-missing").map((x) => x.textContent)).toEqual(["Missing component:update, command:issue on bar-0"]);
    expect(screen.getByTestId("approvals-missing").textContent).toBe("Missing command:issue on Cloud");
    expect((within(row).getByRole("checkbox") as HTMLInputElement).disabled).toBe(true);
    expect(within(screen.getByTestId("approval-first_match-D-1")).queryByTestId("approval-missing")).toBeNull();
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    expect(await screen.findByRole("button", { name: /^Approve 1/ })).toBeTruthy();
  });

  it("says nothing above the list when nothing is missing on the service, and keeps it on the rows of a list of many", () => {
    serve(places);
    const [mine] = waits(1);
    const row = { ...mine!, can_approve: false, missing: [{ end: "upstream" as const, permission: "command:issue" as const, on: mine!.upstream! }] };
    const one = render(() => <ApprovalList rows={waits(2)} ofOne />);
    expect(screen.queryByTestId("approvals-missing")).toBeNull();
    one.unmount();
    render(() => <ApprovalList rows={[row]} />);
    expect(screen.queryByTestId("approvals-missing")).toBeNull();
    expect(screen.getByTestId("approval-missing").textContent).toBe("Missing command:issue on Cloud");
  });

  it("draws nothing when nothing waits", () => {
    serve({});
    const { container } = render(() => <ApprovalList rows={[]} ofOne />);
    expect(within(container).queryByTestId("approvals-list")).toBeNull();
    expect(container.textContent).toBe("");
  });
});
