import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, waitFor, fireEvent } from "../testing/render";
import { createSignal } from "solid-js";
import SecretPicker from "./SecretPicker";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { pickInPicker, typeInPicker } from "./ui/Picker.testkit";
import { serve } from "../testing/server";

// The credential picker of the add-a-component flow (#2460): the secrets of
// the input's kind, chosen by name, and a missing one created in place with
// its kind already set.

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const secrets = [
  { id: uuidFor("s-sim"), name: "sim-community", label: "Sim community", secret_type: "snmp-community", owner_kind: "platform", fields: [] },
  { id: uuidFor("s-login"), name: "kestrel-login", secret_type: "http-basic", owner_kind: "platform", fields: [] },
];
const types = [
  { id: uuidFor("t-api"), name: "api-key", label: "API Key", official: true, fields: [{ name: "key", secret: true }] },
  { id: uuidFor("t-snmp"), name: "snmp-community", label: "SNMP community", official: true, fields: [{ name: "community", secret: true }] },
];

let kindsArrive: Promise<typeof types>;
let release: () => void;

async function mount(listed: object[] = secrets) {
  kindsArrive = new Promise((res) => (release = () => res(types)));
  const server = serve({
    "/auth/me": me,
    "/secrets": { secrets: listed },
    "/components": { components: [] },
    "/secret-types": async () => ({ secret_types: await kindsArrive }),
  });
  const [value, setValue] = createSignal("");
  render(() => (
    <>
      <label for="community">community</label>
      <SecretPicker id="community" secretType="snmp-community" value={value()} onChange={setValue} />
      <output data-testid="value">{value()}</output>
    </>
  ));
  await server.settle();
  return server;
}

afterEach(() => vi.restoreAllMocks());

describe("SecretPicker", () => {
  it("offers only the secrets of the input's kind", async () => {
    await mount();
    release();
    expect(await typeInPicker(screen.getByLabelText("community"), "")).toEqual(["Sim communitysim-community, platform"]);
  });

  it("gives the id of the one picked when two share a name", async () => {
    await mount([
      secrets[0],
      { ...secrets[0], label: "HQ community", id: uuidFor("s-room"), owner_kind: "location", owner_name: "hq" },
    ]);
    release();
    await pickInPicker(screen.getByLabelText("community"), "HQ community");
    expect(screen.getByTestId("value").textContent).toBe(uuidFor("s-room"));
  });

  it("opens the secret form with the kind set, even when the kinds arrive after it opens", async () => {
    await mount();
    fireEvent.click(screen.getByRole("button", { name: /New snmp-community secret/ }));
    await screen.findByRole("dialog");
    release();
    const kind = await waitFor(() => {
      const sel = [...document.querySelectorAll("select")].find((s) => [...s.options].some((o) => o.value === "snmp-community")) as HTMLSelectElement;
      if (!sel) throw new Error("no type select yet");
      return sel;
    });
    await waitFor(() => expect(kind.value).toBe("snmp-community"));
  });
});
