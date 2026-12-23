import { describe, it, expect, afterEach } from "vitest";
import { screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import Approvals from "./Approvals";
import { type Me } from "../lib/auth";
import type { Approval } from "../lib/approvals";
import { serve, type Req, type Table } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";
import { uuidFor } from "../lib/testids";
import { pickInPicker, typeInPicker } from "../components/ui/Picker.testkit";

freezeClock();

// The approvals inbox (#3761). A fake server answers the list (by the kind
// and location the page asks for) and the decisions a test drives.
const admin: Me = { user: { id: "u-1", kind: "person" }, person: { username: "ada" }, permissions: ["*:read", "component:update", "system:update"], grants: [] };
const viewer: Me = { user: { id: "u-2", kind: "person" }, person: { username: "bo" }, permissions: ["*:read"], grants: [] };

const cloud = { kind: "component" as const, id: uuidFor("ucc-cloud"), name: "ucc-cloud", label: "UCC platform" };

function item(over: Partial<Approval>): Approval {
  return {
    id: "ambiguous_match~1", kind: "ambiguous_match", subject: { kind: "record", name: "D-415A", label: "Cisco Room Kit", key: "ucc-device-id" },
    upstream: cloud, reason: "More than one component has serial number SN1.", current_hidden: false,
    choices: [
      { kind: "component", id: uuidFor("codec-1"), name: "codec-1", label: "Codec 1" },
      { kind: "component", id: uuidFor("codec-2"), name: "codec-2", label: "Codec 2" },
    ],
    found: 2, permission: "component:update", can_approve: true, locations: [], waiting_since: ago(60_000),
    ...over,
  } as Approval;
}

const ambiguous = item({});
const move = item({
  id: "link_move~2", kind: "link_move", subject: { kind: "record", name: "D-500", key: "ucc-device-id" },
  reason: "The driver matches it to another component, by serial number SN5.", current: { kind: "component", id: uuidFor("codec-3"), name: "codec-3" }, current_by: "hand",
  choices: [{ kind: "component", id: uuidFor("codec-4"), name: "codec-4" }], found: 1,
});
const notMine = item({
  id: "re_point~3", kind: "re_point", subject: { kind: "record", name: "R-9", key: "ucc-room-id" }, can_approve: false,
  reason: "It has room ID 9, as R-8 does, and R-8 is linked today.", replaces: "R-8", current_hidden: true, choices: [], found: 1,
});
const first = item({
  id: "first_match~5", kind: "first_match", subject: { kind: "record", name: "D-600", key: "ucc-device-id" },
  reason: "Same serial number, SN6. It links only if you approve.",
  choices: [{ kind: "component", id: uuidFor("codec-6"), name: "codec-6", label: "Codec 6" }], found: 1,
});

// Two candidates that share a name, each in its own room of one building
// (#3835): only where they are tells them apart.
const twins = item({
  id: "ambiguous_match~4", subject: { kind: "record", name: "D-777", key: "ucc-device-id" },
  reason: "More than one component has serial number SN7.",
  choices: [
    { kind: "component", id: uuidFor("spare-1"), name: "spare-1", label: "Spare Bar" },
    { kind: "component", id: uuidFor("spare-2"), name: "spare-2", label: "Spare Bar" },
  ],
});
const places = {
  "/locations": {
    locations: [
      { id: uuidFor("hq"), name: "hq", label: "HQ", location_type: "campus" },
      { id: uuidFor("wilkins"), name: "wilkins", label: "Wilkins", location_type: "room", parent_id: uuidFor("hq") },
      { id: uuidFor("curie"), name: "curie", label: "Curie", location_type: "room", parent_id: uuidFor("hq") },
    ],
  },
  "/components": {
    components: [
      { id: uuidFor("spare-1"), name: "spare-1", label: "Spare Bar", location_id: uuidFor("wilkins") },
      { id: uuidFor("spare-2"), name: "spare-2", label: "Spare Bar", location_id: uuidFor("curie") },
    ],
  },
};

async function mount(opts: { me?: Me; list?: (req: Req) => Approval[]; routes?: Table; at?: string } = {}) {
  const server = serve({
    "/auth/me": opts.me ?? admin,
    "/locations": [],
    "/components": { components: [] },
    "/systems": { systems: [] },
    "/location-types": [],
    "/approvals": (req: Req) => ({ approvals: (opts.list ?? (() => [ambiguous, move, notMine]))(req) }),
    ...opts.routes,
  });
  window.history.pushState({}, "", opts.at ?? "/approvals");
  renderRoutes([{ path: "/approvals", component: Approvals }]);
  await server.settle();
  return server;
}

describe("Approvals", () => {
  afterEach(() => {
    window.history.pushState({}, "", "/");
  });

  it("lists each item's kind, record, service, reason and choices", async () => {
    await mount();
    const row = await screen.findByTestId("approval-link_move-D-500");
    expect(within(row).getByText("Link move")).toBeTruthy();
    expect(within(row).getByText("D-500")).toBeTruthy();
    expect(within(row).getByText("UCC platform")).toBeTruthy();
    expect(within(row).getByText(/another component, by serial number SN5/)).toBeTruthy();
    // The proposed thing first, then what it replaces.
    const links = within(row).getByTestId("approval-links");
    expect(links.textContent!.replace(/\s+/g, " ")).toMatch(/^codec-4 ?instead of codec-3 \(linked by a person\)$/);
    // The record reads on one line, whole in its tip.
    expect(within(row).getByText("D-500").className).toContain("whitespace-nowrap");
    expect(screen.getByTestId("approvals-count").textContent).toBe("3");
    const amb = screen.getByTestId("approval-ambiguous_match-D-415A");
    expect(within(amb).getByText("Cisco Room Kit")).toBeTruthy();
    // A row whose target the reader cannot see counts it, says why it is not
    // theirs to approve, and cannot be picked.
    expect(within(row).queryByText(/You can approve only/)).toBeNull();
    const mine = screen.getByTestId("approval-re_point-R-9");
    expect(within(mine).getByText("You can approve only what you can see")).toBeTruthy();
    expect(within(mine).getByText("and 1 you cannot see")).toBeTruthy();
    expect((within(mine).getByRole("checkbox") as HTMLInputElement).disabled).toBe(true);
    // A candidate whose place the reader cannot read has its name alone.
    const pick = within(within(amb).getByTestId("approval-choice")).getByRole("combobox");
    expect(pick.getAttribute("placeholder")).toBe("Choose one of 2…");
    expect(await typeInPicker(pick, "")).toEqual(["Codec 1", "Codec 2"]);
  });

  it("tells two candidates of one name apart by where they are, and sends the uuid of the one chosen", async () => {
    let body: unknown;
    await mount({
      list: () => [twins],
      routes: { ...places, "POST /approvals:approve": (req: Req) => ((body = req.body), { results: [{ id: twins.id, outcome: "approved" }] }) },
    });
    const row = await screen.findByTestId("approval-ambiguous_match-D-777");
    const pick = within(within(row).getByTestId("approval-choice")).getByRole("combobox");
    // Each option is the name, then its whole path on a line of its own, the
    // way the Relationships card's Location column reads.
    await waitFor(async () => expect(await typeInPicker(pick, "")).toEqual(["Spare BarHQ / Wilkins", "Spare BarHQ / Curie"]));
    const details = within(screen.getByRole("listbox")).getAllByRole("option").map((o) => o.lastElementChild?.textContent);
    expect(details).toEqual(["HQ / Wilkins", "HQ / Curie"]);
    // Typing a place finds the one there.
    expect(await typeInPicker(pick, "curie")).toEqual(["Spare BarHQ / Curie"]);
    fireEvent.click(within(screen.getByRole("listbox")).getByRole("option"));
    // The chosen one reads the same way in its row: its name, its path under it.
    await waitFor(() => expect(within(row).getByTestId("approval-chosen-where").textContent).toBe("HQ / Curie"));
    expect((pick as HTMLInputElement).value).toBe("Spare Bar");
    fireEvent.click(screen.getByRole("button", { name: /^Approve 1/ }));
    await waitFor(() => expect(body).toEqual({ items: [{ id: twins.id, choice: uuidFor("spare-2") }] }));
  });

  it("says the match found more than it names from the server's more, not a count of its own", async () => {
    const crowded = item({
      id: "ambiguous_match~9",
      subject: { kind: "record", name: "D-900", key: "ucc-device-id" }, found: 3, more: true,
    });
    await mount({ list: () => [crowded] });
    const row = await screen.findByTestId("approval-ambiguous_match-D-900");
    const pick = within(within(row).getByTestId("approval-choice")).getByRole("combobox");
    expect(pick.getAttribute("placeholder")).toBe("Choose one of more than 2…");
    expect(within(row).getByText("and more besides")).toBeTruthy();
    expect(within(row).queryByText(/you cannot see/)).toBeNull();
  });

  it("counts more than the server named, and says how many of those are hidden", async () => {
    const hidden = item({
      id: "ambiguous_match~10",
      subject: { kind: "record", name: "D-901", key: "ucc-device-id" }, found: 5, more: true,
    });
    await mount({ list: () => [hidden] });
    const row = await screen.findByTestId("approval-ambiguous_match-D-901");
    const pick = within(within(row).getByTestId("approval-choice")).getByRole("combobox");
    expect(pick.getAttribute("placeholder")).toBe("Choose one of more than 4…");
    expect(within(row).getByText("and 2 you cannot see")).toBeTruthy();
    expect(within(row).getByText("and more besides")).toBeTruthy();
  });

  it("approves an ambiguous match only once a choice is made, then says what went through", async () => {
    let body: unknown;
    let done = false;
    const server = await mount({
      list: () => (done ? [move, notMine] : [ambiguous, move, notMine]),
      routes: {
        "POST /approvals:approve": (req: Req) => {
          body = req.body;
          done = true;
          return { results: [{ id: ambiguous.id, outcome: "approved", relationship_id: "r-1" }] };
        },
      },
    });
    const amb = await screen.findByTestId("approval-ambiguous_match-D-415A");
    fireEvent.click(within(amb).getByRole("checkbox"));
    const approveButton = () => screen.getByRole("button", { name: /^Approve/ }) as HTMLButtonElement;
    expect(approveButton().getAttribute("aria-disabled")).toBe("true");
    await pickInPicker(within(within(amb).getByTestId("approval-choice")).getByRole("combobox"), "Codec 2");
    await waitFor(() => expect(approveButton().getAttribute("aria-disabled")).toBeNull());
    expect(approveButton().textContent).toContain("Approve 1");
    fireEvent.click(approveButton());
    await waitFor(() => expect(body).toEqual({ items: [{ id: ambiguous.id, choice: uuidFor("codec-2") }] }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("1 approved"));
    await waitFor(() => expect(screen.queryByTestId("approval-ambiguous_match-D-415A")).toBeNull());
    expect(server.callsTo("POST", "/approvals:approve")).toHaveLength(1);
  });

  it("picks every item the reader may approve, and rejects them", async () => {
    let rejected: unknown;
    await mount({
      routes: {
        "POST /approvals:reject": (req: Req) => {
          rejected = req.body;
          return { results: [{ id: ambiguous.id, outcome: "rejected" }, { id: move.id, outcome: "refused", status: 409, reason: "it changed since it was read: read the list again" }] };
        },
      },
    });
    await screen.findByTestId("approval-re_point-R-9");
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    // The ambiguous one still needs a choice, so one of the two picked approves.
    await waitFor(() => expect(screen.getByRole("button", { name: /^Approve/ }).textContent).toContain("Approve 1"));
    fireEvent.click(screen.getByRole("button", { name: /^Reject 2/ }));
    await waitFor(() => expect(rejected).toEqual({ ids: [ambiguous.id, move.id] }));
    await waitFor(() => expect(screen.getByTestId("approvals-said").textContent).toContain("1 rejected. Refused: it changed since it was read"));
  });

  it("approves a first match with no choice to make, and filters to them (#3889)", async () => {
    let body: unknown;
    const server = await mount({
      list: (req) => [first, move].filter((a) => !req.query.get("kind") || a.kind === req.query.get("kind")),
      routes: {
        ...places,
        "/components": { components: [{ id: uuidFor("codec-6"), name: "codec-6", label: "Codec 6", location_id: uuidFor("wilkins") }] },
        "POST /approvals:approve": (req: Req) => ((body = req.body), { results: [{ id: first.id, outcome: "approved" }] }),
      },
    });
    const row = await screen.findByTestId("approval-first_match-D-600");
    expect(within(row).getByText("First match")).toBeTruthy();
    expect(within(row).getByText(/^Same serial number, SN6\./)).toBeTruthy();
    // The one thing it links to, with where it is: many share a name.
    await waitFor(() => expect(within(row).getByTestId("approval-links").textContent!.trim()).toBe("Codec 6HQ / Wilkins"));
    fireEvent.click(screen.getByRole("radio", { name: "First matches" }));
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes("kind=first_match"))).toBe(true);
    fireEvent.click(within(await screen.findByTestId("approval-first_match-D-600")).getByRole("checkbox"));
    fireEvent.click(screen.getByRole("button", { name: /^Approve 1/ }));
    await waitFor(() => expect(body).toEqual({ items: [{ id: first.id, choice: uuidFor("codec-6") }] }));
  });

  it("asks the server for the kind picked", async () => {
    const server = await mount({ list: (req) => [ambiguous, move, notMine].filter((a) => !req.query.get("kind") || a.kind === req.query.get("kind")) });
    await screen.findByTestId("approval-link_move-D-500");
    fireEvent.click(screen.getByRole("radio", { name: "Link moves" }));
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes("kind=link_move"))).toBe(true);
  });

  it("shows the location named in the address, and asks the server for it", async () => {
    const server = await mount({
      at: "/approvals?location=branch-01",
      routes: { "/locations": { locations: [{ id: uuidFor("branch-01"), name: "branch-01", label: "Branch 01", location_type: "campus" }] } },
    });
    await waitFor(() => expect(screen.getByRole("button", { name: /Branch 01/ })).toBeTruthy());
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes("location=branch-01"))).toBe(true);
  });

  it("narrows to one service, by the ones that have something waiting (#3889)", async () => {
    const second = { kind: "component" as const, id: uuidFor("cloud-2"), name: "cloud-2", label: "Second platform" };
    const other = item({
      id: "first_match~8", kind: "first_match", upstream: second,
      subject: { kind: "record", name: "D-8", key: "ucc-device-id" },
    });
    const server = await mount({ list: (req) => [move, other].filter((a) => !req.query.get("upstream") || a.upstream!.id === req.query.get("upstream")) });
    const pick = (await screen.findByRole("combobox", { name: "Service" })) as HTMLSelectElement;
    expect(Array.from(pick.options).map((o) => o.textContent)).toEqual(["Every service", "UCC platform", "Second platform"]);
    fireEvent.change(pick, { target: { value: uuidFor("cloud-2") } });
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes(`upstream=${uuidFor("cloud-2")}`))).toBe(true);
    // The other service is still there to go back to.
    expect(Array.from(pick.options)).toHaveLength(3);
  });

  it("teaches what lands here when nothing waits", async () => {
    await mount({ list: () => [] });
    expect(await screen.findByTestId("approvals-empty")).toBeTruthy();
    expect(screen.getByText("Nothing waits for you")).toBeTruthy();
  });

  it("says why a reader without component:update sees nothing", async () => {
    await mount({ me: viewer });
    expect(await screen.findByTestId("approvals-denied")).toBeTruthy();
  });
});
