import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, waitFor } from "../../testing/render";
import { at, result, widgetServer, AMP, DISPLAY } from "../../testing/widget_server";
import type { ViewBinding } from "../../lib/binding";
import HealthWidget from "./HealthWidget";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
const report = {
  health: "healthy",
  carried_in: "outage",
  first_recorded_at: "2025-01-01T00:00:00Z",
  transitions: [{ ts: at(-300), health: "healthy" }],
};
// The routes beside /views:run a health widget reads.
const routes = (seesAll: boolean, asked: string[]) => (url: string) => {
  asked.push(url.replace(/^.*\/api\/v1/, ""));
  if (url.includes("/auth/me")) {
    return json({ permissions: ["system:read"], fleet_permissions: seesAll ? ["system:read"] : [], grants: [], user: { id: "u", kind: "human" }, read_only: false });
  }
  if (url.includes("/systems:health")) return json({ systems: [{ system: "a", health: "healthy" }, { system: "b", health: "healthy" }, { system: "c", health: "outage" }] });
  if (url.includes("/health")) return json(report);
  return undefined;
};

const one: ViewBinding = { primitive: "event", kind: "system", refs: ["room"], window_seconds: 600 };
const room = () => result({ metric: undefined, entities: [{ id: AMP, name: "room", kind: "system" }] });

describe("HealthWidget", () => {
  it("draws a system's stretches over the range and its 30-day uptime", async () => {
    const asked: string[] = [];
    const s = widgetServer(room, routes(true, asked));
    const r = render(() => <HealthWidget binding={one} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByTestId("health-uptime").textContent).toContain("of the last 30 days"));
    await waitFor(() => expect(r.getByTestId("health-row").textContent).toContain("outage"));
    expect(r.queryByText(/% healthy/)).toBeNull();
    const ranged = asked.find((u) => u.startsWith(`/systems/${AMP}/health?since=`));
    expect(ranged).toBeTruthy();
  });

  it("gives a component its stretches and no uptime", async () => {
    const s = widgetServer(() => result({ metric: undefined, entities: [{ id: DISPLAY, name: "display", kind: "component" }] }), routes(true, []));
    const r = render(() => <HealthWidget binding={{ ...one, kind: "component", refs: ["display"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByTestId("health-row").textContent).toContain("outage"));
    expect(r.queryByTestId("health-uptime")).toBeNull();
  });

  it("counts the fleet's systems by health, never one health", async () => {
    const s = widgetServer(room, routes(true, []));
    const r = render(() => <HealthWidget binding={{ ...one, refs: undefined }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByTestId("health-counts").textContent).toBe("3 systems2healthy1outage"));
    expect(r.queryByTestId("health-row")).toBeNull();
    expect(s.runs).toHaveLength(0);
  });

  it("shows no counts to a reader who cannot see every system", async () => {
    const asked: string[] = [];
    const s = widgetServer(room, routes(false, asked));
    const r = render(() => <HealthWidget binding={{ ...one, refs: undefined }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toContain("every system"));
    expect(r.queryByTestId("health-counts")).toBeNull();
    expect(asked.some((u) => u.startsWith("/systems:health"))).toBe(false);
  });

  it("says it cannot show an entity the reader cannot see", async () => {
    const s = widgetServer(() => ({ status: 404, detail: "not found" }), routes(true, []));
    const r = render(() => <HealthWidget binding={one} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toContain("You can't see this"));
  });

  it("says a failed health read in plain words", async () => {
    const failing = (url: string) => (url.includes("/health") && !url.includes("systems:health") ? json({ status: 500, detail: "health: pq: deadlock detected" }, 500) : routes(true, [])(url));
    const s = widgetServer(() => result({ metric: undefined, entities: [{ id: DISPLAY, name: "display", kind: "component" }] }), failing);
    const r = render(() => <HealthWidget binding={{ ...one, kind: "component", refs: ["display"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("Couldn't load this."), { timeout: 10_000 });
  }, 15_000);
});
