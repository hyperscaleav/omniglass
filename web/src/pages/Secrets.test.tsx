import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import Secrets from "./Secrets";
import { type Secret } from "../lib/secrets";
import { type SecretType } from "../lib/secret_types";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickTree, selectedTree, treeOptions } from "../components/TreeSelect.testkit";
import { pageHeader } from "../lib/handover";
import { reply, serve, type Server, type Table } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// A secret at the `platform` tier is install-wide, so the server gates the write on
// `platform:<action>` on top of `secret:<action>`. The console must gate the same
// way: a fleet writer (every secret action, at the all scope) holds full fleet
// reach and no install-wide authority, so it must not be offered the Platform scope
// on the create form nor Edit / Delete on a tier row, and it should read which
// capability it is missing rather than earn a 403. Same treatment as the Settings
// page, which meets the same paired gate.
const types: SecretType[] = [
  { id: uuidFor("snmp-community"), name: "snmp-community", label: "SNMP community", namespace: "builtin", official: true, fields: [{ name: "community", type: "string", secret: true, origin: "operator" }] },
];

const seed: Secret[] = [
  { id: uuidFor("s-tier"), name: "poll_community", secret_type: "snmp-community", owner_kind: "platform", fields: [{ name: "community", value: "••••••", secret: true }] },
  { id: uuidFor("s-below"), name: "room_community", secret_type: "snmp-community", owner_kind: "location", owner_name: "room", fields: [{ name: "community", value: "••••••", secret: true }] },
  { id: uuidFor("env-bedrock-key"), name: "bedrock-key", secret_type: "api-key", owner_kind: "platform", fields: [], source: "env", source_var: "OMNIGLASS_SECRET__BEDROCK_KEY" },
];

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const fleetWriter: Me = { user: { id: "u-est", kind: "person" }, person: { username: "sam" }, permissions: ["secret:>"], fleet_permissions: ["secret:>"], grants: [] };
// Every permission, but only at one location: the platform right counts from a
// grant over the whole install alone (#4209).
const siteOwner: Me = { user: { id: "u-site", kind: "person" }, person: { username: "kit" }, permissions: [">"], fleet_permissions: [], grants: [] };

const asides = () => document.querySelectorAll("aside[data-blade]");

// The fake server of the page under test. A blade or the create form reads who is
// signed in and the lists itself, and those reads answer a moment after it opens.
let page: Server;

// over adds or replaces routes: what a write answers, or a list the test changes.
async function mount(me: Me = owner, over: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "/secrets": { secrets: seed },
    "/secret-types": { secret_types: types },
    "/locations": { locations: [] },
    "/location-types": { location_types: [] },
    "/systems": { systems: [] },
    "/components": { components: [] },
    ...over,
  });
  const view = render(() => (
    <SignedIn><Secrets /></SignedIn>
  ));
  await server.settle();
  page = server;
  return Object.assign(view, { server });
}

async function openBlade(name: string): Promise<HTMLElement> {
  fireEvent.click(screen.getByText(name));
  const blade = await waitFor(() => {
    const el = asides()[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await page.settle();
  return blade;
}

async function openCreate() {
  fireEvent.click(screen.getByRole("button", { name: /new secret/i }));
  await page.settle();
}

const scopeOptions = () =>
  Array.from((screen.getByLabelText("Scope") as HTMLSelectElement).options).map((o) => o.value);

describe("Secrets page platform-tier authority", () => {
  it("posts the type handle, never the uuid, when creating a secret (#467)", async () => {
    const { server } = await mount(owner, { "POST /secrets": () => reply({}, 201) });
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    await openCreate();
    const typeSelect = screen.getByLabelText("Type") as HTMLSelectElement;
    fireEvent.change(typeSelect, { target: { value: typeSelect.options[1]?.value ?? typeSelect.options[0].value } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "poll" } });
    fireEvent.input(screen.getByLabelText(/community/i), { target: { value: "s3cr3t" } });
    const submitBtn = screen.getByRole("button", { name: /create secret/i });
    expect(submitBtn).not.toBeDisabled();
    fireEvent.click(submitBtn);
    await waitFor(() => expect(server.callsTo("POST", "/secrets")).toHaveLength(1));
    expect((server.callsTo("POST", "/secrets")[0].body as { secret_type: string }).secret_type).toBe("snmp-community");
  });

  it("offers the Platform scope to a user that holds the install-wide permission", async () => {
    await mount(owner);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    await openCreate();
    expect(scopeOptions()).toContain("platform");
    expect((screen.getByLabelText("Scope") as HTMLSelectElement).value).toBe("platform");
  });

  it("withholds the Platform scope from a fleet writer and names the missing capability", async () => {
    await mount(fleetWriter);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    await openCreate();
    expect(scopeOptions()).not.toContain("platform");
    expect((screen.getByLabelText("Scope") as HTMLSelectElement).value).not.toBe("platform");
    expect(screen.getByText(/platform:create/)).toBeInTheDocument();
  });

  it("hides Edit and Delete on a platform-tier row from a fleet writer and says why", async () => {
    await mount(fleetWriter);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    const blade = await openBlade("poll_community");
    expect(within(blade).queryByLabelText("Edit")).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    expect(within(blade).getByText(/platform:update/)).toBeInTheDocument();
    expect(within(blade).getByText(/platform:delete/)).toBeInTheDocument();
  });

  it("keeps Edit and Delete on a row below the tier for the same fleet writer", async () => {
    await mount(fleetWriter);
    expect(await screen.findByText("room_community")).toBeInTheDocument();
    const blade = await openBlade("room_community");
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    expect(within(blade).queryByText(/platform:update/)).not.toBeInTheDocument();
    fireEvent.click(within(blade).getByLabelText("Edit"));
    expect(within(blade).getByRole("button", { name: /delete/i })).toBeInTheDocument();
  });

  it("withholds the platform tier from an owner of one location and says why", async () => {
    const { server } = await mount(siteOwner);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    await openCreate();
    expect(scopeOptions()).not.toContain("platform");
    expect(screen.getByText(/needs secret:create and platform:create from a grant over the whole install/)).toBeInTheDocument();
    await server.settle();
  });

  it("hides Edit and Delete on a platform-tier row from an owner of one location", async () => {
    const { server } = await mount(siteOwner);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    const blade = await openBlade("poll_community");
    await server.settle();
    expect(within(blade).queryByLabelText("Edit")).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    expect(within(blade).getByText(/platform:delete.* from a grant over the whole install/)).toBeInTheDocument();
  });

  it("keeps Edit and Delete on a platform-tier row for an owner", async () => {
    await mount(owner);
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    const blade = await openBlade("poll_community");
    expect(within(blade).getByLabelText("Edit")).toBeInTheDocument();
    expect(within(blade).queryByText(/platform:update/)).not.toBeInTheDocument();
  });
});

// An env secret (#2223) is the server's environment's: the directory reads
// "From environment" where a stored one shows its fields, and its blade names
// the variable to change and offers no Edit, Delete or reveal, even to an owner.
describe("Secrets page env secrets (#2223)", () => {
  it("reads From environment and offers no write", async () => {
    await mount(owner);
    expect(await screen.findByText("bedrock-key")).toBeInTheDocument();
    expect(screen.getAllByText("From environment").length).toBeGreaterThan(0);
    const blade = await openBlade("bedrock-key");
    expect(within(blade).getByText("OMNIGLASS_SECRET__BEDROCK_KEY")).toBeInTheDocument();
    expect(within(blade).queryByLabelText("Edit")).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /delete/i })).not.toBeInTheDocument();
    expect(within(blade).queryByRole("button", { name: /reveal/i })).not.toBeInTheDocument();
  });
});

// A successful create lands the operator on the new row (#471). Secrets keys
// its rows by uuid, so the page must hand the API-returned row (not the typed
// name) to the blade opener.
describe("Secrets create lands on the new row (#471)", () => {
  it("opens the created secret's blade after a successful create", async () => {
    const created: Secret = { id: uuidFor("s-new"), name: "door-code", secret_type: "snmp-community", owner_kind: "platform", fields: [] };
    let made = false;
    await mount(owner, {
      "POST /secrets": () => {
        made = true;
        return reply(created, 201);
      },
      // The post-create invalidation refetch sees the new row.
      "/secrets": () => ({ secrets: made ? [...seed, created] : seed }),
    });
    expect(await screen.findByText("poll_community")).toBeInTheDocument();
    await openCreate();
    const typeSelect = screen.getByLabelText("Type") as HTMLSelectElement;
    fireEvent.change(typeSelect, { target: { value: "snmp-community" } });
    fireEvent.input(screen.getByLabelText("Name"), { target: { value: "door-code" } });
    fireEvent.input(screen.getByLabelText(/community/i), { target: { value: "s3cr3t" } });
    fireEvent.click(screen.getByRole("button", { name: /create secret/i }));
    const blade = await waitFor(() => {
      const el = asides()[0];
      if (!el) throw new Error("no blade yet");
      return el as HTMLElement;
    });
    expect((await within(blade).findByTestId("secret-name")).textContent).toBe("door-code");
  });
});

// #627 scopes name uniqueness to placement: two locations (or components) may
// legally share a name. The create form's owner picker used to key its
// TreeSelect items on the bare name, so two same-named candidates rendered as
// identical, value-indistinguishable options and the posted owner was an
// ambiguous bare name a scoped write would now 409 on.
describe("Secrets create owner picker survives duplicate names (#627)", () => {
  it("offers two same-named location owners as distinct, independently selectable options", async () => {
    const annexA = { id: uuidFor("loc-annex-a"), name: "annex", location_type: "campus" };
    const annexB = { id: uuidFor("loc-annex-b"), name: "annex", location_type: "campus" };
    const { server } = await mount(owner, { "/secrets": { secrets: [] }, "/locations": { locations: [annexA, annexB] } });
    await openCreate();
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
});

// The type reads the same in the form, the list and the drawer (#2447): the label
// as the primary line, the name beneath it in the data face; the drawer also
// shows the secret's own name.
describe("Secrets type and name presentation (#2447)", () => {
  it("wears the Page header and lists each type by label with its name beneath", async () => {
    await mount(owner);
    await waitFor(() => expect(pageHeader()?.title).toBe("Secrets"));
    const cell = screen.getAllByTestId("secret-type")[0];
    expect(within(cell).getByText("SNMP community")).toBeInTheDocument();
    const nameLine = within(cell).getByText("snmp-community");
    expect(nameLine.className).toContain("font-data");
  });

  it("the drawer shows the type by label and the secret's own name", async () => {
    await mount(owner);
    const blade = await openBlade("poll_community");
    expect(within(blade).getByTestId("secret-name").textContent).toBe("poll_community");
    expect(within(blade).getByText("SNMP community")).toBeInTheDocument();
  });

  it("the create form names the chosen type beneath the picker", async () => {
    await mount(owner);
    await screen.findByText("poll_community");
    await openCreate();
    const typeSelect = screen.getByLabelText("Type") as HTMLSelectElement;
    fireEvent.change(typeSelect, { target: { value: "snmp-community" } });
    expect(screen.getByTestId("type-name").textContent).toBe("snmp-community");
  });
});

// A missing secret field is named on the field, in plain words, and nothing is
// sent (#3903).
describe("New secret refuses a missing field in plain words (#3903)", () => {
  const basic: SecretType = {
    id: uuidFor("basic-auth"), name: "basic-auth", label: "Basic Auth", namespace: "builtin", official: true,
    fields: [
      { name: "username", type: "string", secret: false, origin: "operator" },
      { name: "password", type: "string", secret: true, origin: "operator" },
    ],
  };

  it("marks username and password, focuses the first and posts nothing", async () => {
    const { server } = await mount(owner, { "/secret-types": { secret_types: [basic] } });
    await openCreate();
    // The drawer takes the focus a moment after it opens; a person clicks later.
    await waitFor(() => expect(screen.getByRole("button", { name: "Close" })).toHaveFocus());
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "a4 Secret" } });
    fireEvent.change(screen.getByLabelText("Type"), { target: { value: "basic-auth" } });
    fireEvent.click(screen.getByRole("button", { name: /create secret/i }));
    await server.settle();
    expect(screen.getByLabelText("username")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByLabelText("password")).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByText("Type the username.", { selector: "p" })).toBeInTheDocument();
    expect(screen.getByText("Type the password.", { selector: "p" })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByLabelText("username")).toHaveFocus());
    expect(server.callsTo("POST", "/secrets")).toHaveLength(0);
  });
});
