import { describe, it, expect, vi, afterEach } from "vitest";
import { cleanup, fireEvent, render, screen } from "../testing/render";
import PowerCard from "./PowerCard";
import { idleWatch } from "../testing/idle_watch";
import * as confirm from "../lib/confirm";
import { answerConfirms, resetAnswers } from "../lib/confirm.testkit";
import { serve } from "../testing/server";
import { SignedIn } from "../testing/signed_in";
import type { Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";

// What feeds a component, and its power cycle (#3753).

const me: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [] };

const supply = (over: Record<string, unknown> = {}) => ({
  command_type: "power-cycle",
  feeder: "rack-pdu",
  feeder_id: uuidFor("pdu"),
  port: "4",
  port_word: "outlet",
  state: "on",
  current: 0.42,
  ...over,
});

async function draw(power: Record<string, unknown>, extra: Record<string, unknown> = {}) {
  const server = serve({
    "/auth/me": me,
    "/views:watch": idleWatch,
    "/components/{name}/power": { component: "codec-1", supplies: [supply()], command_type: "power-cycle", ...power },
    "POST /components/{name}/commands:issue": { id: 1 },
    ...extra,
  });
  render(() => <SignedIn><PowerCard id="codec-1" name="codec-1" /></SignedIn>);
  await server.settle();
  return server;
}

afterEach(() => {
  cleanup();
  resetAnswers();
  vi.restoreAllMocks();
});

describe("PowerCard", () => {
  it("shows the outlet that feeds it, its state and current", async () => {
    await draw({});
    const card = screen.getByTestId("leaf-power");
    expect(card.textContent).toContain("rack-pdu");
    expect(card.textContent).toContain("Outlet 4");
    expect(card.textContent).toContain("0.42 A");
  });

  it("asks first, then issues the cycle", async () => {
    answerConfirms(true);
    const server = await draw({});
    fireEvent.click(screen.getByRole("button", { name: "Power cycle" }));
    await server.settle();
    expect(server.callsTo("POST", "/components/codec-1/commands:issue").map((c) => c.body)).toEqual([{ command_type: "power-cycle" }]);
  });

  it.each([
    [7, "7 devices lose their network while it restarts."],
    [1, "1 device loses its network while it restarts."],
    [undefined, ""],
  ])("warns in the question when %s get their network through it", async (network_dependents, warning) => {
    const asked = vi.spyOn(confirm, "confirmAction").mockResolvedValue(false);
    await draw({ network_dependents });
    fireEvent.click(screen.getByRole("button", { name: "Power cycle" }));
    expect(asked.mock.calls[0][0].body).toBe(`Outlet 4 on rack-pdu turns off, then on again.${warning && ` ${warning}`}`);
  });

  it("does nothing when the question is declined", async () => {
    answerConfirms(false);
    const server = await draw({});
    fireEvent.click(screen.getByRole("button", { name: "Power cycle" }));
    await server.settle();
    expect(server.callsTo("POST", "/components/codec-1/commands:issue")).toHaveLength(0);
  });

  it("says why it cannot be cycled and takes no click", async () => {
    await draw({ refusal: "outlet 4 on rack-pdu is off, so a cycle would only turn it on" });
    expect(screen.getByTestId("power-refusal").textContent).toContain("Outlet 4 on rack-pdu is off");
    expect((screen.getByRole("button", { name: "Power cycle" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("names a PDU the reader cannot open without a link", async () => {
    await draw({ supplies: [supply({ hidden: true, feeder_id: undefined, port: undefined, state: undefined, current: undefined })] });
    expect(screen.getByTestId("leaf-power").querySelector("a")).toBeNull();
    expect(screen.getByTestId("leaf-power").textContent).toContain("rack-pdu");
    expect(screen.getByTestId("leaf-power").textContent).not.toContain("Outlet");
  });

  it("draws nothing when nothing feeds it", async () => {
    await draw({ supplies: [], command_type: undefined, refusal: "no power connection says what feeds this component" });
    expect(screen.queryByTestId("leaf-power")).toBeNull();
  });
});
