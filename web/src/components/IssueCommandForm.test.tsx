import { describe, it, expect } from "vitest";
import { createSignal } from "solid-js";
import { render, fireEvent, screen, waitFor, flush } from "../testing/render";
import IssueCommandForm from "./IssueCommandForm";
import Drawer from "./Drawer";
import { commandTypesQuery } from "../lib/command_types";
import { revalidated } from "../lib/read";
import { type Me } from "../lib/auth";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";

// What was typed for a command stays while the form's choices are read again,
// and another command or component starts empty (#4203).
const admin: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };
const schema = (names: string[]) => ({ type: "object", properties: Object.fromEntries(names.map((n) => [n, { type: "string" }])), required: [] });
const types = (extra: string[] = []) => ({
  command_types: [
    { name: "set-note", official: true, settle_window_seconds: 5, params_schema: schema(["note", ...extra]) },
    { name: "set-other", official: true, settle_window_seconds: 5, params_schema: schema(["note"]) },
  ],
});

async function mount() {
  const server = serve({
    "/auth/me": admin,
    "/command-types": types(),
    "/property-types": { properties: [] },
    "/metric-types": { metric_types: [] },
    "POST /components/{name}/commands": { id: 1, command_type: "set-note", phase: "issued" },
  });
  const [component, setComponent] = createSignal("cam-1");
  render(() => (
    <SignedIn>
      <Drawer open={true} onClose={() => {}} title="Issue a command">
        <IssueCommandForm component={component()} name={component()} types={["set-note", "set-other"]} close={() => {}} />
      </Drawer>
    </SignedIn>
  ));
  await server.settle();
  const command = () => screen.getByLabelText("Command") as HTMLSelectElement;
  const note = () => screen.getByLabelText("Note") as HTMLInputElement;
  const pick = (name: string) => fireEvent.change(command(), { target: { value: name } });
  const choicesChange = async () => {
    server.set("/command-types", types(["extra"]));
    await revalidated(commandTypesQuery.key);
    await server.settle();
    await waitFor(() => screen.getByLabelText("Extra"));
  };
  return { server, note, pick, choicesChange, setComponent };
}

describe("IssueCommandForm", () => {
  it("keeps what was typed when the choices change", async () => {
    const { note, pick, choicesChange } = await mount();
    pick("set-note");
    fireEvent.input(note(), { target: { value: "hello" } });
    await choicesChange();
    expect(note().value).toBe("hello");
    expect((screen.getByLabelText("Extra") as HTMLInputElement).value).toBe("");
  });

  it("starts empty for another command, and again when coming back", async () => {
    const { note, pick } = await mount();
    pick("set-note");
    fireEvent.input(note(), { target: { value: "hello" } });
    pick("set-other");
    expect(note().value).toBe("");
    pick("set-note");
    expect(note().value).toBe("");
  });

  it("starts empty for another component", async () => {
    const { note, pick, setComponent } = await mount();
    pick("set-note");
    fireEvent.input(note(), { target: { value: "hello" } });
    setComponent("cam-2");
    flush();
    expect(note().value).toBe("");
  });
});
