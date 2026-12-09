import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, cleanup } from "../testing/render";
import { Show, createSignal } from "solid-js";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import AlarmActions from "./AlarmActions";
import { SendCommandHost } from "./SendCommandButton";
import { type Me } from "../lib/auth";
import { type Endpoint } from "../lib/endpoints";
import { type Driver } from "../lib/drivers";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";
import { fireEvent, screen, waitFor } from "../testing/render";
import { Router, Route } from "@solidjs/router";

const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, person: { username: "ada" }, permissions, grants: [] });
const alarm = { id: "a-1", message: "no signal", component: "cam-1", raised_at: "2026-11-23T00:00:00Z" };

const driver = (commands: string[]) =>
  [{ id: uuidFor("lumen-drv"), name: "lumen-http", label: "Lumen", official: true, spec: { version: 1, transport: "https", commands: commands.map((c) => ({ command_type: c, request: {} })) } }] as Driver[];
const endpoints = [{ id: uuidFor("lumen-ep"), name: "http", component_id: "u-1", driver: "lumen-http" }] as Endpoint[];

const commandTypes = [{ name: "set-power", settle_window_seconds: 15, target_property_type: "power-state", official: true }];
const powerState = { name: "power-state", data_type: "string", validation: { enum: ["on", "off", "standby"] }, official: true };

function api(who: Me, drivers: Driver[], properties: unknown[]) {
  return serve({
    "/auth/me": who,
    "/endpoints": { endpoints },
    "/drivers": { drivers },
    "/command-types": { command_types: commandTypes },
    "/property-types": { properties },
    "/metric-types": { metric_types: [] },
  });
}

async function mount(who: Me, show: Parameters<typeof AlarmActions>[0]["show"], drivers: Driver[] = driver(["set-power"])) {
  const server = api(who, drivers, [powerState]);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const r = render(() => (
    <QueryClientProvider client={qc}>
      <Router>
        <Route path="*" component={() => <><AlarmActions componentId="u-1" alarm={alarm} show={show} /><SendCommandHost /></>} />
      </Router>
    </QueryClientProvider>
  ));
  await server.settle();
  return r;
}

afterEach(cleanup);

describe("AlarmActions", async () => {
  // The group is not drawn when no member is: an empty flex item would still
  // take a gap in its row.
  it("draws no group for a caller who may use none of its members", async () => {
    const { container } = await mount(me(["component:read"]), { ack: true, snooze: true, troubleshoot: true });
    expect(container.querySelector("[data-alarm-actions]")).toBeNull();
  });

  it("draws the group once one member is allowed", async () => {
    const { container, getByRole } = await mount(me(["alarm:acknowledge"]), { ack: true, snooze: true });
    expect(container.querySelector("[data-alarm-actions]")).not.toBeNull();
    expect(getByRole("button", { name: "Acknowledge" })).toBeInTheDocument();
  });

  // Send command (#2466): the command form with the component filled in.
  it("offers Send command to a caller who may issue, where a driver binds a command", async () => {
    const { container } = await mount(me(["command:issue"]), { command: true });
    const group = container.querySelector("[data-alarm-actions]");
    expect(group).not.toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "Send command" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog.textContent).toContain("Issue a command to cam-1");
    // One command is bound, so it is chosen, and its value is the select.
    const value = (await screen.findByLabelText("Value")) as HTMLSelectElement;
    expect([...value.options].map((o) => o.value).filter(Boolean)).toEqual(["on", "off", "standby"]);
    // The form's open state is module-wide: close it so the next test starts shut.
    fireEvent.keyDown(dialog, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  });

  // A list re-keys its rows on each poll; the form is not in the row, so it
  // (and what was typed in it) outlives the row that opened it.
  it("keeps the form open when the row that opened it is gone", async () => {
    const [shown, setShown] = createSignal(true);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const server = api(me(["command:issue"]), driver(["set-power"]), []);
    render(() => (
      <QueryClientProvider client={qc}>
        <Router>
          <Route path="*" component={() => <><Show when={shown()}><AlarmActions componentId="u-1" alarm={alarm} show={{ command: true }} /></Show><SendCommandHost /></>} />
        </Router>
      </QueryClientProvider>
    ));
    await server.settle();
    fireEvent.click(await screen.findByRole("button", { name: "Send command" }));
    await screen.findByRole("dialog");
    setShown(false);
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  // The shell unmounts when the session ends (a 401, a back to /login) while
  // the form is open. The next person to sign in gets a fresh shell, not the
  // last person's form.
  it("does not reopen the form when the shell is mounted again", async () => {
    const first = await mount(me(["command:issue"]), { command: true });
    fireEvent.click(await screen.findByRole("button", { name: "Send command" }));
    await screen.findByRole("dialog");
    first.unmount();
    cleanup();
    await mount(me(["command:issue"]), { command: true });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("draws no Send command without the permission or without a command to send", async () => {
    await mount(me(["alarm:acknowledge"]), { ack: true, command: true });
    expect(screen.queryByRole("button", { name: "Send command" })).toBeNull();
    cleanup();
    const { container } = await mount(me(["command:issue"]), { command: true }, driver([]));
    expect(screen.queryByRole("button", { name: "Send command" })).toBeNull();
    expect(container.querySelector("[data-alarm-actions]")).toBeNull();
  });

  it("keeps the one non-wrapping group with Send command among its members", async () => {
    const { container } = await mount(me(["command:issue", "alarm:acknowledge"]), { ack: true, command: true });
    const group = container.querySelector("[data-alarm-actions]")!;
    expect(group.className).toContain("flex-nowrap");
    expect(group.querySelectorAll("button").length).toBe(2);
  });
});
