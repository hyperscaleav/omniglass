import { flush } from "solid-js";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, screen, waitFor, within, render } from "../testing/render";
import ApprovalList from "./ApprovalList";
import type { Approval } from "../lib/approvals";
import { uuidFor } from "../lib/testids";
import { reply, serve, type Req } from "../testing/server";
import { FakeResizeObserver, installFakeResizeObserver } from "../testing/resize_observer";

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

  it("stacks each item when the list is too narrow for the table, with what it links to in view", async () => {
    const undo = installFakeResizeObserver();
    try {
      serve(places);
      const [mine] = pending(1);
      const row = { ...mine!, choices: [{ kind: "component", id: uuidFor("bar-0"), name: "bar-0", slot: { kind: "slot", id: uuidFor("s"), name: "Display" } }] } as unknown as Approval;
      const { container } = render(() => <ApprovalList rows={[row]} />);
      expect(container.querySelector("table")).not.toBeNull();
      const ro = FakeResizeObserver.all.at(-1)!;
      ro.send(390);
      flush();
      expect(container.querySelector("table")).toBeNull();
      const card = screen.getByTestId("approval-first_match-D-0");
      for (const t of ["D-0", "Links to", "bar-0", "Matched on", "Serial number", "SN0"]) expect(card.textContent).toContain(t);
      expect(within(card).getByTestId("approval-slot")).toBeTruthy();
      expect(within(card).getByRole("checkbox", { name: "Pick D-0" })).toBeTruthy();
      fireEvent.click(within(card).getByRole("checkbox", { name: "Pick D-0" }));
      expect(card.getAttribute("data-picked")).toBe("true");
      // The table's pick-all box is gone with its header, so the toolbar has one.
      expect(screen.getAllByRole("checkbox", { name: "Pick every item" })).toHaveLength(1);
      ro.send(1200);
      flush();
      expect(container.querySelector("table")).not.toBeNull();
    } finally {
      undo();
    }
  });

  it("chooses from the candidates in the stacked item", async () => {
    const undo = installFakeResizeObserver();
    try {
      serve(places);
      const [mine] = pending(1);
      const row = { ...mine!, id: uuidFor("ambiguous"), kind: "ambiguous_match", found: 2, choices: [{ kind: "component", id: uuidFor("a"), name: "a" }, { kind: "component", id: uuidFor("b"), name: "b" }] } as unknown as Approval;
      render(() => <ApprovalList rows={[row]} />);
      FakeResizeObserver.all.at(-1)!.send(390);
      flush();
      const card = screen.getByTestId("approval-ambiguous_match-D-0");
      expect(within(card).getByTestId("approval-choice")).toBeTruthy();
      expect(within(card).getByRole("combobox", { name: "What D-0 links to" })).toBeTruthy();
    } finally {
      undo();
    }
  });

  it("draws nothing when nothing is pending", () => {
    serve({});
    const { container } = render(() => <ApprovalList rows={[]} />);
    expect(within(container).queryByTestId("approvals-list")).toBeNull();
    expect(container.textContent).toBe("");
  });
});
