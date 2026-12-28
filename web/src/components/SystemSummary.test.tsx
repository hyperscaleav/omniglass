import { describe, it, expect, afterEach, vi } from "vitest";
import { render, screen, within } from "../testing/render";
import SystemSummary from "./SystemSummary";
import { type FleetView } from "../lib/fleet";
import { type FleetHealth } from "../lib/health";
import { uuidFor } from "../lib/testids";
import { MAJOR_LEVEL, SEEDED_LEVELS } from "../lib/testseverity";
import { serve } from "../testing/server";

// The brief system card a location holding several systems shows (#872). Its alarm
// lines wear the severity catalog's label and color (#921), worst first, so an
// operator level renders exactly like a shipped one with no console change.

const sys = uuidFor("ss-sys");
const who = (fleet: string[]) => ({ user: { id: uuidFor("ss-u"), kind: "person" }, permissions: ["system:read", "component:read"], fleet_permissions: fleet, grants: [] });
const owner = who(["component:read", "system:read"]);
const view = {
  locations: [],
  systems: [{ id: sys, name: "huddle", label: "Huddle", location: null, health: "degraded", dots: [] }],
} as unknown as FleetView;
const health = {
  health: "degraded",
  slots: [
    {
      name: "display", label: "Display", quorum: 1, satisfying: 1, healthy: 1, short: 0, spare: 0,
      impaired: true, active: true, assigned_to: ["display-1"], down: [],
      alarms: [
        { id: "al-1", component: "display-1", component_id: uuidFor("ss-c1"), severity: "major", message: "Lamp hours high", raised_at: "2026-10-18T10:00:00Z" },
        { id: "al-2", component: "display-1", component_id: uuidFor("ss-c1"), severity: "warning", message: "Fan slow", raised_at: "2026-10-18T11:00:00Z" },
      ],
    },
  ],
  systems: [],
  transitions: [],
} as unknown as FleetHealth;

async function mount() {
  const server = serve({
    "/auth/me": owner,
    "/views/fleet": view,
    "/systems/{name}/health": health,
    "/systems": { systems: [] },
    "/standards": { standards: [] },
    "/severity-levels": { severity_levels: [...SEEDED_LEVELS, MAJOR_LEVEL] },
  });
  const r = render(() => <SystemSummary systemId={sys} />);
  await server.settle();
  return r;
}

describe("SystemSummary", () => {
  afterEach(() => vi.restoreAllMocks());

  it("leaves the counts out when some occupants are hidden, and says how many (#4069)", async () => {
    const hid = { ...health, slots: [{ ...(health as { slots: object[] }).slots[0], hidden: 2 }] } as unknown as FleetHealth;
    const server = serve({ "/auth/me": owner, "/views/fleet": view, "/systems/{name}/health": hid, "/systems": { systems: [] }, "/standards": { standards: [] }, "/severity-levels": { severity_levels: [...SEEDED_LEVELS, MAJOR_LEVEL] } });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const card = screen.getByTestId(`system-summary-${sys}`);
    expect(card.textContent).not.toMatch(/\d+ components?/);
    expect(within(card).getByTestId("summary-hidden-occupants")).toHaveTextContent("2 not visible to you");
  });

  it.each([
    ["a reader who may not read every component", [], false],
    ["a reader of every component", ["component:read"], true],
  ])("says 0 components only where it is known: %s (#4086)", async (_who, fleet, says) => {
    const server = serve({ "/auth/me": who(fleet), "/views/fleet": view, "/systems/{name}/health": { ...health, slots: [] }, "/systems": { systems: [] }, "/standards": { standards: [] }, "/severity-levels": { severity_levels: SEEDED_LEVELS } });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    expect(screen.getByTestId(`system-summary-${sys}`).textContent!.includes("0 components")).toBe(says);
  });

  // A component in no slot is counted nowhere the reader can be told of it, so
  // any count they are shown could be too low (#4100).
  it.each([
    ["a reader of everything", ["component:read", "system:read"], true],
    ["a reader of one location", [], false],
  ])("counts components and child systems only for who sees them all: %s", async (_who, fleet, counted) => {
    const child = { kind: "system", id: uuidFor("half"), name: "half", health: "healthy", slot: "halves", outside_slot: false, alarms: [] };
    const dots = [{ component: uuidFor("ss-c1"), name: "display-1", health: "healthy", primary: true, shared: false }];
    const server = serve({ "/auth/me": who(fleet), "/views/fleet": { ...view, systems: [{ ...view.systems![0], dots }] }, "/systems/{name}/health": { ...health, members: [child] }, "/systems": { systems: [] }, "/standards": { standards: [] }, "/severity-levels": { severity_levels: SEEDED_LEVELS } });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const text = screen.getByTestId(`system-summary-${sys}`).textContent!;
    expect(text.includes("1 component")).toBe(counted);
    expect(text.includes("1 system")).toBe(counted);
  });

  // With the counts left off, no separator is left hanging after the standard.
  it("ends its line with the standard when no count is given", async () => {
    const server = serve({ "/auth/me": who([]), "/views/fleet": view, "/systems/{name}/health": health, "/systems": { systems: [{ id: sys, name: "boardroom", standard: "huddle" }] }, "/standards": { standards: [] }, "/severity-levels": { severity_levels: SEEDED_LEVELS } });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const card = screen.getByTestId(`system-summary-${sys}`);
    const line = within(card).getByText("huddle").parentElement!;
    expect(line.textContent).toBe("huddle");
  });

  it("renders each alarm's severity by the catalog's label and color, worst first", async () => {
    await mount();
    const card = screen.getByTestId(`system-summary-${sys}`);
    const chips = [...card.querySelectorAll<HTMLElement>("[data-severity]")];
    expect(chips.map((c) => c.textContent)).toEqual(["Major", "Warning"]);
    expect(chips[0].classList.contains("badge-average")).toBe(true);
    expect(chips[1].className).toContain("badge-warning");
    expect(within(card).getByText("Lamp hours high")).toBeTruthy();
  });

  // Counted as the system's own page counts them (#3645).
  it.each([
    ["only child systems", [], /2 systems/, /component/],
    ["both", [{ component: uuidFor("ss-c1"), name: "display-1", health: "healthy", primary: true, shared: false }], /1 component·2 systems/, /components/],
  ])("counts child systems beside components on a system holding %s", async (_what, dots, says, never) => {
    const child = (id: string) => ({ kind: "system", id: uuidFor(id), name: id, health: "healthy", slot: "halves", outside_slot: false, alarms: [] });
    const server = serve({
      "/auth/me": owner,
      "/views/fleet": { ...view, systems: [{ ...view.systems![0], dots }] },
      "/systems/{name}/health": { ...health, members: [child("half-a"), child("half-b")] },
      "/systems": { systems: [] },
      "/standards": { standards: [] },
      "/severity-levels": { severity_levels: SEEDED_LEVELS },
    });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const text = screen.getByTestId(`system-summary-${sys}`).textContent!;
    expect(text).toMatch(says);
    expect(text).not.toMatch(never);
  });

  // A system short of components reads healthy and lists the Warning that says
  // so, with the slot it names (#3697): never an "incomplete" health.
  it("lists the system's own Warning with the slot it names, and offers no incomplete health", async () => {
    const server = serve({
      "/auth/me": owner,
      "/views/fleet": view,
      "/systems/{name}/health": {
        ...health, health: "healthy",
        slots: [{ ...health.slots![0], assigned_to: [], alarms: [], satisfying: 0, healthy: 0, short: 1 }],
        alarms: [{ id: "own", severity: "warning", message: "A slot has no spare left", raised_at: "2026-10-18T10:00:00Z", slots: [{ slot: "display" }] }],
      },
      "/systems": { systems: [] },
      "/standards": { standards: [] },
      "/severity-levels": { severity_levels: SEEDED_LEVELS },
    });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const card = screen.getByTestId(`system-summary-${sys}`);
    expect(card).toHaveTextContent("A slot has no spare left");
    expect(card).not.toHaveTextContent("incomplete");
    expect(within(card).getByText("display")).toBeTruthy();
  });
});
