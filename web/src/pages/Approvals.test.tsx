import { describe, it, expect, afterEach, vi } from "vitest";
import { cleanup, screen, waitFor, fireEvent, within, renderRoutes } from "../testing/render";
import Approvals from "./Approvals";
import { type Me } from "../lib/auth";
import type { Approval } from "../lib/approvals";
import { reply, serve, type Req, type Table } from "../testing/server";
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
    upstream: cloud, matched_on: { field: "Serial number", value: "SN1", components: [] }, current_hidden: false,
    choices: [
      { kind: "component", id: uuidFor("codec-1"), name: "codec-1", label: "Codec 1" },
      { kind: "component", id: uuidFor("codec-2"), name: "codec-2", label: "Codec 2" },
    ],
    found: 2, permissions: [], missing: [], can_approve: true, locations: [], proposed_at: ago(60_000),
    ...over,
  } as Approval;
}

const ambiguous = item({});
const move = item({
  id: "link_move~2", kind: "link_move", subject: { kind: "record", name: "D-500", key: "ucc-device-id" },
  matched_on: { field: "Serial number", value: "SN5", components: [] }, current: { kind: "component", id: uuidFor("codec-3"), name: "codec-3" }, current_by: "hand",
  choices: [{ kind: "component", id: uuidFor("codec-4"), name: "codec-4" }], found: 1,
});
const notMine = item({
  id: "re_point~3", kind: "re_point", subject: { kind: "record", name: "R-9", key: "ucc-room-id" }, can_approve: false,
  matched_on: { field: "UCC room id", value: "9", components: [] }, current_hidden: true, choices: [], found: 1,
});
const first = item({
  id: "first_match~5", kind: "first_match", subject: { kind: "record", name: "D-600", key: "ucc-device-id" },
  matched_on: { field: "Serial number", value: "SN6", components: [] },
  choices: [{ kind: "component", id: uuidFor("codec-6"), name: "codec-6", label: "Codec 6" }], found: 1,
});

// Two candidates that share a name, each in its own room of one building
// (#3835): only where they are tells them apart.
const twins = item({
  id: "ambiguous_match~4", subject: { kind: "record", name: "D-777", key: "ucc-device-id" },
  matched_on: { field: "Serial number", value: "SN7", components: [] },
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
    "/components": { components: [{ id: cloud.id, name: cloud.name, system_count: 0 }, { id: uuidFor("cloud-2"), name: "cloud-2", system_count: 0 }] },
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

  it("lists each item's kind, record, service, what it matched on and choices", async () => {
    await mount({ routes: {
      ...places,
      "/components": { components: [{ id: uuidFor("codec-3"), name: "codec-3", label: "Codec 3", location_id: uuidFor("wilkins") }] },
    } });
    const row = await screen.findByTestId("approval-link_move-D-500");
    expect(screen.getAllByRole("columnheader").map((h) => h.textContent!.trim()).slice(1)).toEqual(["Kind", "Record or port", "Matched on", "Links to", "Proposed"]);
    expect(within(row).getByText("Link move")).toBeTruthy();
    expect(within(row).getByText("D-500")).toBeTruthy();
    // The service opens where its links are (#4036); a choice opens what it is.
    expect(within(row).getByRole("link", { name: "UCC platform" }).getAttribute("href")).toBe(`/components/${cloud.id}?tab=relationships`);
    expect(within(row).getByRole("link", { name: "codec-4" }).getAttribute("href")).toMatch(/^\/components\/[^?]+$/);
    expect(within(row).getByTestId("matched-on").textContent).toBe("Serial number SN5");
    // The proposed thing first, then where the link is now.
    const links = within(row).getByTestId("approval-links");
    await waitFor(() => expect(links.textContent!.replace(/\s+/g, " ")).toBe("codec-4Linked now: codec-3, HQ / Wilkins"));
    // The record reads on one line, whole in its tip.
    expect(within(row).getByText("D-500").className).toContain("whitespace-nowrap");
    expect(screen.getByTestId("approvals-count").textContent).toBe("3");
    const amb = screen.getByTestId("approval-ambiguous_match-D-415A");
    expect(within(amb).getByText("Cisco Room Kit")).toBeTruthy();
    // A row whose target the reader cannot see counts it, names nothing linked
    // to it, and cannot be picked.
    const mine = screen.getByTestId("approval-re_point-R-9");
    expect(within(mine).queryByText(/^replaces/)).toBeNull();
    expect(within(mine).getByTestId("approval-links").textContent!.trim()).toBe("1 you cannot see");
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
    // way the Relationships tab's Location column reads.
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

  it("names what is missing on the one choice the reader may not approve, once it is picked (#3889)", async () => {
    const codec2 = ambiguous.choices![1]!;
    await mount({ list: () => [item({ missing: [{ end: "downstream", permission: "component:update", on: codec2 }, { end: "downstream", permission: "command:issue", on: codec2 }] })] });
    const row = await screen.findByTestId("approval-ambiguous_match-D-415A");
    const pick = within(within(row).getByTestId("approval-choice")).getByRole("combobox");
    expect(within(row).queryByTestId("approval-missing")).toBeNull();
    await pickInPicker(pick, "Codec 2");
    await waitFor(() => expect(within(row).getByTestId("approval-missing").textContent).toBe("Missing component:update, command:issue on Codec 2"));
    const approve = () => screen.getByRole("button", { name: /^Approve/ });
    expect(approve().getAttribute("aria-disabled")).toBe("true");
    await pickInPicker(pick, "Codec 1");
    await waitFor(() => expect(within(row).queryByTestId("approval-missing")).toBeNull());
    await waitFor(() => expect(approve().getAttribute("aria-disabled")).toBeNull());
  });

  it("lists the choices with nothing to pick when the reader can approve none of them", async () => {
    await mount({ list: () => [item({ can_approve: false, missing: [
      { end: "upstream", permission: "component:update", on: cloud }, { end: "upstream", permission: "command:issue", on: cloud },
      ...ambiguous.choices!.map((on) => ({ end: "downstream" as const, permission: "command:issue" as const, on })),
    ] })] });
    const row = await screen.findByTestId("approval-ambiguous_match-D-415A");
    expect(within(row).queryByTestId("approval-choice")).toBeNull();
    expect((within(row).getByRole("checkbox") as HTMLInputElement).disabled).toBe(true);
    expect(within(row).getAllByTestId("approval-missing").map((x) => x.textContent)).toEqual([
      "Missing component:update, command:issue on UCC platform", "Missing command:issue on Codec 1, Codec 2",
    ]);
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
    expect(screen.getByTestId("approvals-count").textContent).toBe("3");
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    // The count reads the rows picked out of the rows shown, as the filter count does.
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("2 of 3 picked"));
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
    expect(within(row).getByTestId("matched-on").textContent).toBe("Serial number SN6");
    // The one thing it links to, with where it is: many share a name.
    await waitFor(() => expect(within(row).getByTestId("approval-links").textContent!.trim()).toBe("Codec 6HQ / Wilkins"));
    fireEvent.click(screen.getByRole("radio", { name: "First matches" }));
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes("kind=first_match"))).toBe(true);
    fireEvent.click(within(await screen.findByTestId("approval-first_match-D-600")).getByRole("checkbox"));
    fireEvent.click(screen.getByRole("button", { name: /^Approve 1/ }));
    await waitFor(() => expect(body).toEqual({ items: [{ id: first.id, choice: uuidFor("codec-6") }] }));
  });

  it("does not say approving failed when it got no answer (#4212)", async () => {
    await mount({ list: () => [first], routes: { ...places, "POST /approvals:approve": () => Promise.reject(new TypeError("Failed to fetch")) } });
    fireEvent.click(within(await screen.findByTestId("approval-first_match-D-600")).getByRole("checkbox"));
    fireEvent.click(await screen.findByRole("button", { name: /^Approve 1/ }));
    const said = await screen.findByText(/The server could not be reached/);
    expect(said.textContent).toBe("The server could not be reached. This may or may not have been saved. Check before you try again.");
  });

  it("names the slot of the system approving fills, and of a choice once it is chosen (#3756)", async () => {
    const room = (n: string, slot?: { name: string; label: string }) => ({ kind: "system" as const, id: uuidFor(n), name: n, label: n.toUpperCase(), slot });
    const meetings = { name: "meetings", label: "Meeting service" };
    // An item's id is the server's own text, not a row's uuid.
    const waits = (kind: "first_match" | "ambiguous_match", record: string, ...choices: ReturnType<typeof room>[]) =>
      item({ id: `${kind}~${record}`, kind, subject: { kind: "record", name: record, key: "ucc-room-id" }, choices, found: choices.length });
    await mount({ list: () => [
      waits("first_match", "R-1", room("east", meetings)),
      waits("first_match", "R-2", room("north")),
      waits("ambiguous_match", "R-3", room("west", meetings), room("south")),
    ] });
    expect(within(await screen.findByTestId("approval-first_match-R-1")).getByTestId("approval-slot").textContent).toBe("Slot: Meeting service");
    expect(within(screen.getByTestId("approval-first_match-R-2")).queryByTestId("approval-slot")).toBeNull();
    const several = screen.getByTestId("approval-ambiguous_match-R-3");
    expect(within(several).queryByTestId("approval-slot")).toBeNull();
    await pickInPicker(within(several).getByLabelText("What R-3 links to"), "WEST");
    await waitFor(() => expect(within(several).getByTestId("approval-slot").textContent).toBe("Slot: Meeting service"));
  });

  it("says where a re-point's one thing is, and nothing of where it is now", async () => {
    const codec = { kind: "component" as const, id: uuidFor("spare-1"), name: "spare-1", label: "Spare Bar" };
    await mount({ list: () => [item({
      id: "re_point~7", kind: "re_point", subject: { kind: "record", name: "D-701", key: "ucc-device-id" }, replaces: "D-700", current: codec, choices: [codec], found: 1,
    })], routes: places });
    const row = await screen.findByTestId("approval-re_point-D-701");
    expect(within(row).getByText(/^replaces/).textContent).toBe("replaces D-700");
    await waitFor(() => expect(within(row).getByTestId("approval-links").textContent!.trim()).toBe("Spare BarHQ / Wilkins"));
  });

  it("names the component that carries the value a system matched on (#3889)", async () => {
    const carrier = (name: string, label: string) => ({ kind: "component", id: uuidFor(name), name, label });
    await mount({ list: () => [item({
      id: "first_match~6", kind: "first_match", subject: { kind: "record", name: "room-9", key: "ucc-room-id" }, found: 1,
      matched_on: { field: "UCC room id", value: "room-9", components: [carrier("touch-1", "Touch Control"), carrier("panel-1", "Scheduling Panel")] },
      choices: [{ kind: "system", id: uuidFor("boardroom"), name: "boardroom", label: "Boardroom" }],
    } as Partial<Approval>)] });
    const cell = await screen.findByTestId("matched-on");
    expect([...cell.children].map((l) => l.textContent)).toEqual(["UCC room id room-9", "on Touch Control, Scheduling Panel"]);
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

  it("narrows to one service, by the ones that have something pending (#3889)", async () => {
    const second = { kind: "component" as const, id: uuidFor("cloud-2"), name: "cloud-2", label: "Second platform" };
    const other = item({
      id: "first_match~8", kind: "first_match", upstream: second,
      subject: { kind: "record", name: "D-8", key: "ucc-device-id" },
    });
    const server = await mount({ list: (req) => [move, other].filter((a) => !req.query.get("upstream") || a.upstream!.name === req.query.get("upstream")) });
    const pick = (await screen.findByRole("combobox", { name: "Service or switch" })) as HTMLSelectElement;
    expect(Array.from(pick.options).map((o) => o.textContent)).toEqual(["Every service and switch", "UCC platform", "Second platform"]);
    fireEvent.change(pick, { target: { value: "cloud-2" } });
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(server.callsTo("GET", "/approvals").some((c) => c.query.includes("upstream=cloud-2"))).toBe(true);
    // The other service is still there to go back to.
    expect(Array.from(pick.options)).toHaveLength(3);
  });

  it("shows the service named in the address, as the Unmatched tab's link gives it", async () => {
    await mount({ at: `/approvals?upstream=${cloud.id}&kind=link_move`, list: () => [move] });
    const pick = (await screen.findByRole("combobox", { name: "Service or switch" })) as HTMLSelectElement;
    await waitFor(() => expect(pick.selectedOptions[0]!.textContent).toBe("UCC platform"));
  });

  it("lists a service once, whether the address has its name or its uuid (#3889)", async () => {
    for (const ref of [cloud.id, cloud.name]) {
      cleanup();
      await mount({ at: `/approvals?upstream=${ref}`, list: () => [move] });
      const pick = (await screen.findByRole("combobox", { name: "Service or switch" })) as HTMLSelectElement;
      await waitFor(() => expect(Array.from(pick.options).map((o) => o.textContent)).toEqual(["Every service and switch", "UCC platform"]));
      expect(pick.selectedOptions[0]!.textContent).toBe("UCC platform");
    }
  });

  it("addresses a service by its uuid when any component the reader sees has its name (#3889)", async () => {
    // The other ucc-cloud has nothing pending, so no item names it. The server
    // still answers a bare name that two components share with a 409.
    const second = { kind: "component" as const, id: uuidFor("cloud-2"), name: "cloud-2", label: "Second platform" };
    const other = item({
      id: "first_match~11", kind: "first_match", upstream: second,
      subject: { kind: "record", name: "D-11", key: "ucc-device-id" },
    });
    const seen = [cloud, second, { id: uuidFor("other-ucc"), name: cloud.name }].map((c) => ({ id: c.id, name: c.name, system_count: 0 }));
    await mount({ routes: {
      "/components": { components: seen },
      "/approvals": (req: Req) => {
        const ref = req.query.get("upstream");
        if (ref === cloud.name) return reply({ status: 409, title: "Conflict", detail: "more than one component is named ucc-cloud" }, 409);
        return { approvals: [move, other].filter((a) => !ref || ref === a.upstream!.id || ref === a.upstream!.name) };
      },
    } });
    const pick = (await screen.findByRole("combobox", { name: "Service or switch" })) as HTMLSelectElement;
    await waitFor(() => expect(Array.from(pick.options).map((o) => o.value)).toEqual(["", cloud.id, "cloud-2"]));
    fireEvent.change(pick, { target: { value: pick.options[1]!.value } });
    await waitFor(() => expect(screen.getByTestId("approvals-count").textContent).toBe("1"));
    expect(screen.getByTestId("approval-link_move-D-500")).toBeTruthy();
    expect(screen.queryByTestId("approvals-error")).toBeNull();
  });

  // What a switch's tables say is on its ports (#4167).
  const sw = { kind: "component" as const, id: uuidFor("sw-1"), name: "sw-1", label: "Core switch" };
  const onPort = (port: string, name: string, over: Partial<Approval> = {}, connection: Partial<NonNullable<Approval["connection"]>> = {}) =>
    item({
      id: `proposed_connection~${name}~x`, kind: "proposed_connection", subject: { kind: "port", name: port }, upstream: sw, matched_on: undefined, found: 1,
      choices: [{ kind: "component", id: uuidFor(name), name }],
      connection: { kind: "network-link", upstream_port: port, evidence: [{ table: "lldpRemTable", row: "0.1.1", field: "lldpRemSysName", value: name, port }], ends: [], also_proposed: [], ...connection },
      ...over,
    });

  it("lists a proposed connection with its port, its evidence and what it ends", async () => {
    await mount({
      list: () => [
        onPort("ge1", "bar-1"),
        onPort("ge3", "cam-1", {}, {
          ends: [{ relationship_id: uuidFor("old"), kind: "network-link", upstream_port: "ge2" }],
          evidence: [{ table: "lldpRemTable", row: "0.3.1", field: "lldpRemSysName", value: "cam-1", port: "ge3" }, { table: "dot1qTpFdbTable", row: "r", field: "dot1qTpFdbAddress", value: "02:00:00:00:00:02", port: "ge9" }],
        }),
      ],
    });
    const plain = within(await screen.findByTestId("approval-proposed_connection-ge1"));
    expect(plain.getByText("Proposed connection")).toBeTruthy();
    expect(plain.getByRole("link", { name: "Core switch" })).toBeTruthy();
    expect(plain.getByRole("link", { name: "bar-1" })).toBeTruthy();
    expect(plain.getByTestId("approval-evidence").textContent).toBe("LLDP neighbor bar-1");
    expect(plain.queryByTestId("approval-ends")).toBeNull();
    const moved = within(screen.getByTestId("approval-proposed_connection-ge3"));
    expect(moved.getByTestId("approval-ends").textContent).toBe("Ends: connected to, on port ge2");
    // An entry that names another port says which.
    expect(moved.getByTestId("approval-evidence").textContent).toBe("LLDP neighbor cam-1Forwarding table 02:00:00:00:00:02on port ge9");
  });

  it("says when the switch sees one device on a port two components are proposed on", async () => {
    await mount({ list: () => [onPort("ge2", "cam-1", {}, { also_proposed: [{ kind: "component", id: uuidFor("tp-1"), name: "tp-1" }] })] });
    const row = within(await screen.findByTestId("approval-proposed_connection-ge2"));
    expect(row.getByTestId("approval-also-proposed").textContent).toBe("One device on this port, also proposed: tp-1");
    expect(row.getByRole("link", { name: "tp-1" })).toBeTruthy();
  });

  it("approves every connection one switch proposes in one go, but for one with a right missing", async () => {
    const missing = [{ end: "downstream" as const, permission: "command:issue" as const, on: { kind: "component" as const, id: uuidFor("tp-1"), name: "tp-1" } }];
    let sent: unknown;
    const server = await mount({
      at: "/approvals?upstream=sw-1&kind=proposed_connection",
      list: () => [onPort("ge1", "bar-1"), onPort("ge2", "cam-1"), onPort("ge3", "tp-1", { can_approve: false, missing })],
      routes: { "POST /approvals:approve": (req: Req) => { sent = req.body; return { results: [{ id: "a", outcome: "approved" }, { id: "b", outcome: "approved" }] }; } },
    });
    expect(server.callsTo("GET", "/approvals")[0]!.query).toBe("?kind=proposed_connection&upstream=sw-1");
    expect((await screen.findByRole("checkbox", { name: "Pick ge3 on Core switch" }) as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByTestId("approval-missing").textContent).toBe("Missing command:issue on tp-1");
    fireEvent.click(screen.getByRole("checkbox", { name: "Pick every item" }));
    fireEvent.click(await screen.findByRole("button", { name: "Approve 2" }));
    await waitFor(() => expect(sent).toEqual({ items: [{ id: "proposed_connection~bar-1~x", choice: uuidFor("bar-1") }, { id: "proposed_connection~cam-1~x", choice: uuidFor("cam-1") }] }));
  });

  it("teaches what lands here when nothing is pending", async () => {
    await mount({ list: () => [] });
    expect(await screen.findByTestId("approvals-empty")).toBeTruthy();
    expect(screen.getByText("Nothing pending for you")).toBeTruthy();
  });

  it("reads the list again every 10 seconds, with no loading state, and keeps what a person picked", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    let rows: Approval[] = [ambiguous, move];
    let reads = 0;
    await mount({ list: () => ((reads += 1), rows.map((r) => ({ ...r }))) });
    await vi.advanceTimersByTimeAsync(100);
    expect(screen.getByTestId("approvals-count").textContent).toBe("2");

    // Pick a row, choose a candidate in another, and leave its list open.
    fireEvent.click(within(screen.getByTestId("approval-link_move-D-500")).getByRole("checkbox"));
    const amb = () => screen.getByTestId("approval-ambiguous_match-D-415A");
    const combo = within(within(amb()).getByTestId("approval-choice")).getByRole("combobox") as HTMLInputElement;
    await pickInPicker(combo, "Codec 2");
    await vi.advanceTimersByTimeAsync(100);
    await typeInPicker(combo, "");
    expect(screen.getByRole("listbox")).toBeTruthy();

    // Someone else decides one item and the match proposes another.
    rows = [ambiguous, first];
    const before = reads;
    await vi.advanceTimersByTimeAsync(10_000);
    expect(reads).toBeGreaterThan(before);

    // The new item shows, the decided one is gone, and nothing flashed.
    expect(screen.getByTestId("approval-first_match-D-600")).toBeTruthy();
    expect(screen.queryByTestId("approval-link_move-D-500")).toBeNull();
    // The decided item's pick is dropped from the count; the other pick stays.
    expect(screen.getByTestId("approvals-count").textContent).toBe("1 of 2 picked");
    expect(screen.queryByTestId("approvals-loading")).toBeNull();
    // The choice and the open list on the row that stayed are as they were.
    expect((within(within(amb()).getByTestId("approval-choice")).getByRole("combobox") as HTMLInputElement).value).toBe("Codec 2");
    expect(screen.getByRole("listbox")).toBeTruthy();
    expect((within(amb()).getByRole("checkbox", { hidden: true }) as HTMLInputElement).checked).toBe(true);
    vi.useRealTimers();
  });

  it("says why a reader without component:update sees nothing", async () => {
    await mount({ me: viewer });
    expect(await screen.findByTestId("approvals-denied")).toBeTruthy();
  });
});
