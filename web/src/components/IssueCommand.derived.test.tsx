import "@testing-library/jest-dom/vitest";
import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "../testing/render";
import IssueCommand, { createCommandReach, type CommandTarget } from "./IssueCommand";
import { reply, serve } from "../testing/server";
import type { Me } from "../lib/auth";

// The commands a component has through what feeds it (#3753): the picker
// offers the power cycle through a PDU outlet in plain words, even where the
// component's own driver binds no command, and shows the server's reason when
// a cycle is refused.
const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, person: { username: "ada" }, permissions, grants: [] });
const target: CommandTarget = { component: "amp-1", name: "amp-1", componentId: "amp-1" };

const cycle = (over: Record<string, unknown> = {}) => ({
  command_type: "power-cycle", label: "Power cycle through Power Conditioner, outlet 3", relationship_id: "r-1",
  via: { component: "Power Conditioner", component_id: "pdu-1" }, noun: "outlet", instance: "3", allowed: true, ...over,
});

function Host() {
  const reach = createCommandReach(() => target);
  return (
    <>
      <IssueCommand target={target} reach={reach} />
      <p data-testid="unreachable">{reach.unreachable() ? "none" : "reachable"}</p>
    </>
  );
}

function mount(permissions: string[], derived: unknown[] | "forbidden", extra: Record<string, unknown> = {}) {
  const server = serve({
    "/auth/me": me(permissions),
    "/endpoints": { endpoints: [] },
    "/drivers": { drivers: [] },
    "/command-types": { command_types: [{ name: "power-cycle", label: "Power Cycle", settle_window_seconds: 90, target_property_type: "outlet-state", official: true }] },
    "/property-types": { properties: [] },
    "/metric-types": { metric_types: [] },
    "/components/{name}/commands:derived": derived === "forbidden" ? () => reply({ title: "Forbidden", status: 403 }, 403) : { component: "amp-1", commands: derived },
    ...extra,
  });
  render(() => <Host />);
  return server;
}

afterEach(cleanup);

describe("the cycles a component has through what feeds it", () => {
  it("offers Issue a command on a component no driver reaches, and words the choice in plain words", async () => {
    const server = mount(["command:issue"], [cycle()]);
    fireEvent.click(await screen.findByRole("button", { name: "Issue a command" }));
    await server.settle();
    const pick = (await screen.findByLabelText("Command")) as HTMLSelectElement;
    expect([...pick.options].map((o) => o.textContent)).toContain("Power cycle through Power Conditioner, outlet 3");
    expect(screen.getByTestId("unreachable").textContent).toBe("reachable");
  });

  it("titles the drawer with the component's label, not its name", async () => {
    target.label = "Amplifier";
    try {
      const server = mount(["command:issue"], [cycle()]);
      fireEvent.click(await screen.findByRole("button", { name: "Issue a command" }));
      await server.settle();
      expect(await screen.findByText("Issue a command to Amplifier")).toBeInTheDocument();
    } finally {
      delete target.label;
    }
  });

  it("shows a cycle the server refused as disabled with its reason", async () => {
    const reason = "Outlet 1 of Power Conditioner also powers Codec. Cycling it would turn them off too.";
    const server = mount(["command:issue"], [cycle({ allowed: false, reason })]);
    fireEvent.click(await screen.findByRole("button", { name: "Issue a command" }));
    await server.settle();
    const pick = (await screen.findByLabelText("Command")) as HTMLSelectElement;
    const opt = [...pick.options].find((o) => o.textContent?.includes("Power cycle through"))!;
    expect(opt.disabled).toBe(true);
    expect(opt.textContent).toBe("Power cycle through Power Conditioner, outlet 3 (not available)");
    const line = screen.getByTestId("cycle-unavailable");
    expect(line.textContent).toContain("Power cycle through Power Conditioner, outlet 3");
    expect(line.textContent).toContain(reason);
    expect(line.className).toContain("text-base-content/70");
  });

  it("issues the cycle by its type and shows the server's reason when it is refused", async () => {
    let body: unknown;
    const server = mount(["command:issue"], [cycle()], {
      "POST /components/{name}/commands:issue": (req: { body: unknown }) => {
        body = req.body;
        return reply({ title: "Conflict", status: 409, detail: "outlet 3 of Power Conditioner also feeds codec-9, so cycling it would cut them too" }, 409);
      },
    });
    fireEvent.click(await screen.findByRole("button", { name: "Issue a command" }));
    await server.settle();
    const pick = (await screen.findByLabelText("Command")) as HTMLSelectElement;
    fireEvent.change(pick, { target: { value: "via:r-1" } });
    await server.settle();
    expect(screen.queryByLabelText("Value")).toBeNull();
    fireEvent.click(await screen.findByRole("button", { name: "Issue" }));
    const alert = await screen.findByTestId("issue-command-error");
    expect(body).toEqual({ command_type: "power-cycle" });
    expect(alert.textContent).toContain("also feeds codec-9");
  });

  it("lists a cycle the caller may not send, disabled, with why", async () => {
    const server = mount(["command:issue"], [cycle({ allowed: false, reason: "you may not send commands to Power Conditioner" }), cycle({ command_type: "poe-cycle", label: "PoE cycle through Core Switch, port 5", via: { component: "Core Switch", component_id: "sw-1" }, noun: "port", instance: "5", relationship_id: "r-2" })]);
    fireEvent.click(await screen.findByRole("button", { name: "Issue a command" }));
    await server.settle();
    const pick = (await screen.findByLabelText("Command")) as HTMLSelectElement;
    const denied = [...pick.options].find((o) => o.textContent?.startsWith("Power cycle through Power Conditioner"))!;
    expect(denied.disabled).toBe(true);
    expect(denied.textContent).toContain("(not available)");
    expect(screen.getAllByTestId("cycle-unavailable")).toHaveLength(1);
    expect(screen.getByTestId("cycle-unavailable").textContent).toContain("you may not send commands to Power Conditioner");
    const ok = [...pick.options].find((o) => o.textContent?.startsWith("PoE cycle"))!;
    expect(ok.disabled).toBe(false);
  });

  it("keeps the old empty answer when nothing feeds the component, and when the read is refused", async () => {
    mount(["command:issue"], []);
    await waitFor(() => expect(screen.getByTestId("unreachable").textContent).toBe("none"));
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
    cleanup();
    mount(["command:issue"], "forbidden");
    await waitFor(() => expect(screen.getByTestId("unreachable").textContent).toBe("none"));
  });

  it("does not ask for them without command:issue", async () => {
    const server = mount(["component:read"], [cycle()]);
    await server.settle();
    expect(screen.queryByRole("button", { name: "Issue a command" })).toBeNull();
    expect(server.calls.some((c) => c.path.endsWith("commands:derived"))).toBe(false);
  });
});
