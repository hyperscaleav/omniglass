import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within, render } from "../testing/render";
import ApprovalList from "./ApprovalList";
import type { Approval } from "../lib/approvals";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req } from "../testing/server";

// ApprovalList: what is pending, on the Approvals page (#3889), with a new platform's
// whole list. A Relationships tab decides its own rows by the same lib/decisions.

const pending = (n: number): Approval[] =>
  Array.from({ length: n }, (_, i) => ({
    id: `first_match~${i}`, kind: "first_match", subject: { kind: "record", name: `D-${i}`, key: "ucc-device-id" },
    upstream: { kind: "component", id: uuidFor("cloud"), name: "cloud", label: "Cloud" }, matched_on: { field: "Serial number", value: `SN${i}`, components: [] },
    current_hidden: false, choices: [{ kind: "component", id: uuidFor(`bar-${i}`), name: `bar-${i}` }], found: 1, more: false,
    permissions: [], missing: [], can_approve: true, locations: [], proposed_at: new Date().toISOString(),
  }) as Approval);

// The lists the choices' places are read from.
const places = { "/components": { components: [] }, "/systems": { systems: [] }, "/locations": { locations: [] } };

type Items = { items: { id: string }[] };

describe("ApprovalList", () => {
  afterEach(cleanup);

  it("picks every item, and approves more than one call takes, saying how far it got", async () => {
    const sizes: number[] = [];
    let release = () => {};
    const held = new Promise<void>((r) => { release = r; });
    serve({
      ...places,
      "POST /approvals:approve": async (req: Req) => {
        const { items } = req.body as Items;
        sizes.push(items.length);
        if (sizes.length === 2) await held;
        return { results: items.map((x) => ({ id: x.id, outcome: "approved" })) };
      },
    });
    render(() => <ApprovalList rows={pending(620)} />);
    expect(within(screen.getByTestId("approvals-list")).getByText("Pending")).toBeTruthy();
    expect(screen.getByTestId("approvals-count").textContent).toBe("620");
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Approve 620/ }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("Approving 620: 500 done so far."));
    release();
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("620 approved."));
    expect(sizes).toEqual([500, 120]);
  });

  it("says what went through when a later call fails", async () => {
    let calls = 0;
    serve({
      ...places,
      "POST /approvals:approve": (req: Req) =>
        ++calls === 1 ? { results: (req.body as Items).items.map((x) => ({ id: x.id, outcome: "approved" })) } : reply({ status: 500, title: "Internal Server Error", detail: "try later" }, 500),
    });
    render(() => <ApprovalList rows={pending(501)} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(await screen.findByRole("button", { name: /^Approve 501/ }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("500 approved of 501, then it stopped: try later"));
  });

  it("says on a row what the reader is missing to approve it", () => {
    serve(places);
    const [mine] = pending(1);
    const row = { ...mine!, can_approve: false, missing: [{ end: "upstream" as const, permission: "command:issue" as const, on: mine!.upstream! }] };
    render(() => <ApprovalList rows={[row]} />);
    expect(screen.getByTestId("approval-missing").textContent).toBe("Missing command:issue on Cloud");
    expect((screen.getByRole("checkbox", { name: "Pick D-0" }) as HTMLInputElement).disabled).toBe(true);
  });

  it("draws nothing when nothing is pending", () => {
    serve({});
    const { container } = render(() => <ApprovalList rows={[]} />);
    expect(within(container).queryByTestId("approvals-list")).toBeNull();
    expect(container.textContent).toBe("");
  });
});
