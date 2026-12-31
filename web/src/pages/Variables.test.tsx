import "@testing-library/jest-dom/vitest";
import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Variables from "./Variables";
import { type Variable } from "../lib/variables";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickTree, selectedTree, treeOptions } from "../components/TreeSelect.testkit";
import { serve, reply } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// A variable at the `platform` tier is install-wide, so the server gates the write
// on `platform:<action>` on top of `variable:<action>`. The console must gate the
// same way: a fleet writer (every variable action, at the all scope) holds full
// fleet reach and no install-wide authority, so it must not be offered the
// Platform scope on the create form nor Edit / Delete on a tier row, and it should
// read which capability it is missing rather than earn a 403. The fake
// server answers the reads.
const seed: Variable[] = [
  { id: uuidFor("v-tier"), name: "poll-interval", value_type: "int", owner_kind: "platform", value: 60 },
  { id: uuidFor("v-below"), name: "room_poll", value_type: "int", owner_kind: "location", owner_name: "room", value: 30 },
];

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const fleetWriter: Me = { user: { id: "u-est", kind: "person" }, person: { username: "sam" }, permissions: ["variable:*"], fleet_permissions: ["variable:*"], grants: [] };
// Every permission, but only at one location: the platform right counts from a
// grant over the whole install alone (#4209).
const siteOwner: Me = { user: { id: "u-site", kind: "person" }, person: { username: "kit" }, permissions: [">"], fleet_permissions: [], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

async function mount(me: Me = owner, answers: { variables?: Variable[]; locations?: unknown[] } = {}) {
  const server = serve({
    "/auth/me": me,
    "/variables": { variables: answers.variables ?? seed },
    "/locations": { locations: answers.locations ?? [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
  });
  const r = render(() => (
    <SignedIn>
      <Variables />
    </SignedIn>
  ));
  await server.settle();
  return Object.assign(r, { server });
}

async function openBlade(name: string): Promise<HTMLElement> {
  fireEvent.click(screen.getByText(name));
  return waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
}

const scopeOptions = () =>
  Array.from((screen.getByLabelText("Scope") as HTMLSelectElement).options).map((o) => o.value);

describe("Variables page platform-tier authority", () => {
  afterEach(() => vi.restoreAllMocks());

  it("offers the Platform scope to a user that holds the install-wide permission", async () => {
    await mount(owner);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    expect(scopeOptions()).toContain("platform");
    expect((screen.getByLabelText("Scope") as HTMLSelectElement).value).toBe("platform");
  });

  it("withholds the Platform scope from a fleet writer and names the missing capability", async () => {
    const { server } = await mount(fleetWriter);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    // The form's own read of who is signed in answers a moment after it opens.
    await server.settle();
    // The control the server would refuse is not offered, and the default falls to
    // the most specific tier the caller may actually write at.
    expect(scopeOptions()).not.toContain("platform");
    expect((screen.getByLabelText("Scope") as HTMLSelectElement).value).not.toBe("platform");
    expect(screen.getByText(/platform:create/)).toBeInTheDocument();
  });

  it("hides Edit and Delete on a platform-tier row from a fleet writer and says why", async () => {
    const { server } = await mount(fleetWriter);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    const blade = await openBlade("poll-interval");
    await server.settle();
    expect(within(blade).queryByLabelText("Edit")).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    expect(within(blade).getByText(/platform:update/)).toBeInTheDocument();
    expect(within(blade).getByText(/platform:delete/)).toBeInTheDocument();
  });

  it("keeps Edit and Delete on a row below the tier for the same fleet writer", async () => {
    const { server } = await mount(fleetWriter);
    expect(await screen.findByText("room_poll")).toBeInTheDocument();
    const blade = await openBlade("room_poll");
    await server.settle();
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    expect(within(blade).queryByText(/platform:update/)).not.toBeInTheDocument();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });

  it("withholds the platform tier from an owner of one location and says why", async () => {
    const { server } = await mount(siteOwner);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    await server.settle();
    expect(scopeOptions()).not.toContain("platform");
    expect(screen.getByText(/needs variable:create and platform:create from a grant over the whole install/)).toBeInTheDocument();
    await server.settle();
  });

  it("hides Edit and Delete on a platform-tier row from an owner of one location", async () => {
    const { server } = await mount(siteOwner);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    const blade = await openBlade("poll-interval");
    await server.settle();
    expect(within(blade).queryByLabelText("Edit")).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    expect(within(blade).getByText(/platform:delete.* from a grant over the whole install/)).toBeInTheDocument();
  });

  it("keeps Edit and Delete on a platform-tier row for an owner", async () => {
    const { server } = await mount(owner);
    expect(await screen.findByText("poll-interval")).toBeInTheDocument();
    const blade = await openBlade("poll-interval");
    await server.settle();
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    expect(within(blade).queryByText(/platform:update/)).not.toBeInTheDocument();
  });
});

// #627 scopes name uniqueness to placement: two locations (or systems, or
// components) may legally share a name. The create form's owner picker used
// to key its TreeSelect items on the bare name, so two same-named candidates
// rendered as identical, value-indistinguishable options and the posted
// owner was an ambiguous bare name a scoped write would now 409 on.
describe("Variables create owner picker survives duplicate names (#627)", () => {
  afterEach(() => vi.restoreAllMocks());

  it("offers two same-named location owners as distinct, independently selectable options", async () => {
    const annexA = { id: uuidFor("loc-annex-a"), name: "annex", location_type: "campus" };
    const annexB = { id: uuidFor("loc-annex-b"), name: "annex", location_type: "campus" };
    const { server } = await mount(owner, { variables: [], locations: [annexA, annexB] });
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    fireEvent.change(screen.getByLabelText("Scope"), { target: { value: "location" } });
    await server.settle();
    const ownerSelect = await screen.findByLabelText("Location");
    expect(await treeOptions(ownerSelect)).toEqual(["Choose…", "annex", "annex"]);
    fireEvent.keyDown(ownerSelect, { key: "Escape" });

    await pickTree(ownerSelect, 1);
    expect(await selectedTree(ownerSelect)).toEqual([1]);
    await pickTree(ownerSelect, 2);
    expect(await selectedTree(ownerSelect)).toEqual([2]);
  });

  it("labels the location picker after the scope moves to it from another owner kind", async () => {
    const { server } = await mount(owner, { variables: [], locations: [{ id: uuidFor("loc-hq-v"), name: "hq", label: "HQ", location_type: "campus" }] });
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    fireEvent.change(screen.getByLabelText("Scope"), { target: { value: "system" } });
    expect(await screen.findByLabelText("System")).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText("Scope"), { target: { value: "location" } });
    await server.settle();
    // The label must point at the picker now on screen, not the one it replaced:
    // clicking a <label for> whose target left the page does nothing.
    const label = (await screen.findByText("Location", { selector: "label" })) as HTMLLabelElement;
    const target = document.getElementById(label.htmlFor);
    expect(target?.isConnected).toBe(true);
    await pickTree(target as HTMLElement, "HQ");
  });
});

// A value that will not parse is named on the Value field, in plain words, and
// nothing is sent (#3903).
describe("New variable refuses a bad value in plain words (#3903)", () => {
  afterEach(() => vi.restoreAllMocks());

  async function openWith(type: string, value: string) {
    const { server } = await mount(owner);
    fireEvent.click(screen.getByRole("button", { name: /new variable/i }));
    await server.settle();
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "Test var" } });
    fireEvent.change(screen.getByLabelText("Type"), { target: { value: type } });
    fireEvent.input(screen.getByLabelText("Value"), { target: { value } });
    fireEvent.click(screen.getByRole("button", { name: /create variable/i }));
    await server.settle();
    return server;
  }

  it("marks bad JSON on the Value field", async () => {
    const server = await openWith("json", "{bad");
    expect(screen.getByLabelText("Value")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText(/^That is not valid JSON\./, { selector: "p" })).toBeInTheDocument();
    expect(screen.queryByText("The operation failed.")).not.toBeInTheDocument();
    expect(server.callsTo("POST", "/variables")).toHaveLength(0);
  });

  it("marks a fraction where a whole number is needed", async () => {
    const server = await openWith("int", "1.5");
    expect(screen.getByLabelText("Value")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText("Type a whole number, like 30.", { selector: "p" })).toBeInTheDocument();
    expect(server.callsTo("POST", "/variables")).toHaveLength(0);
  });
});

// #4240: emptying a number or JSON value says what to type.
describe("Variables page, emptying a value and pressing Save", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    ["int", 60, "Type a whole number, like 30."],
    ["float", 1.5, "Type a number, like 1.5."],
    ["json", { a: 1 }, 'That is not valid JSON. Type something like {"key": "value"}, [1, 2], 5 or "text".'],
  ])("says what an emptied %s value must be, and sends nothing", async (type, value, words) => {
    const { server } = await mount(owner, { variables: [{ id: uuidFor("v-empty"), name: "empty-me", value_type: type, owner_kind: "platform", value }] });
    const blade = await openBlade("empty-me");
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(blade).findByLabelText("Value"), { target: { value: "" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await server.settle();
    expect(within(blade).getAllByRole("alert").map((a) => a.textContent)).toContain(words);
    expect(blade.textContent).not.toContain("The operation failed.");
    expect(server.callsTo("PATCH", `/variables/${uuidFor("v-empty")}`)).toHaveLength(0);
  });
});

// #4386: a number the browser cannot hold exactly is refused before it is
// sent, and one already stored is not written back by a save of something else.
describe("Variables page, a number too large to hold exactly", () => {
  afterEach(() => vi.restoreAllMocks());

  const words = /Too large to hold exactly\..*9007199254740991/;
  const id = uuidFor("v-big");
  const big = (value_type: string, value: unknown): Variable => ({ id, name: "big-one", value_type, owner_kind: "platform", value });

  async function save(variable: Variable, field: string, text: string) {
    const { server } = await mount(owner, { variables: [variable] });
    server.set(`PATCH /variables/${id}`, variable);
    const blade = await openBlade("big-one");
    fireEvent.click(await within(blade).findByRole("button", { name: "Edit" }));
    fireEvent.input(await within(blade).findByLabelText(field), { target: { value: text } });
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await server.settle();
    return { server, blade };
  }

  it.each([
    ["int", 60, "9007199254740993"],
    ["int", 60, "99999999999999999999"],
    ["json", { a: 1 }, '{"a":9007199254740993}'],
  ])("refuses a large %s value on edit and sends nothing", async (type, value, text) => {
    const { server, blade } = await save(big(type, value), "Value", text);
    expect(within(blade).getAllByRole("alert").some((a) => words.test(a.textContent ?? ""))).toBe(true);
    expect(server.callsTo("PATCH", `/variables/${id}`)).toHaveLength(0);
  });

  it("saves a new label over a stored large number without sending the value", async () => {
    // As the server's answer reads in a browser: already rounded.
    const { server } = await save(big("json", JSON.parse('{"a":9007199254740993}')), "Label", "Renamed");
    expect(server.callsTo("PATCH", `/variables/${id}`).map((c) => c.body)).toEqual([{ label: "Renamed" }]);
  });
});

describe("Variables page row names", () => {
  it("names each open button by the variable's label or name, not its id", async () => {
    await mount(owner, { variables: [{ ...seed[0], label: "Poll Interval" }, seed[1]] });
    expect(screen.getByRole("button", { name: "Open Poll Interval" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Open room_poll" })).toBeTruthy();
  });
});

// The list holds what the caller may read (#4228), so an empty one says there
// are none only to someone who reads them all.
describe("Variables page empty list", () => {
  afterEach(() => vi.restoreAllMocks());

  it("says there are no variables to someone who reads everything", async () => {
    await mount(owner, { variables: [] });
    expect(await screen.findByText("No variables yet.")).toBeInTheDocument();
  });

  it("claims only what it can see to someone whose role covers one location", async () => {
    await mount(siteOwner, { variables: [] });
    expect(await screen.findByText("No variables you can see.")).toBeInTheDocument();
    expect(screen.queryByText("No variables yet.")).not.toBeInTheDocument();
  });
});

// The footer beside Save says why a save failed, so the panel does not say it
// again (#4436).
describe("Variables page, a save the server refuses", () => {
  it("says why once", async () => {
    const { server } = await mount(owner);
    server.set("PATCH /variables/{id}", () => reply({ title: "Unprocessable Entity", status: 422, detail: "the database is read only" }, 422));
    const blade = await openBlade("room_poll");
    await server.settle();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    fireEvent.input(await within(blade).findByLabelText("Value"), { target: { value: "45" } });
    fireEvent.click(within(blade).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(within(blade).getByTestId("save-error")).toHaveTextContent("the database is read only"));
    await server.settle();
    expect(within(blade).getAllByText("the database is read only")).toHaveLength(1);
  });
});
