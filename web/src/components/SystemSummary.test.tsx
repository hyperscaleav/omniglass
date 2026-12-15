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
const view = {
  locations: [],
  systems: [{ id: sys, name: "huddle", label: "Huddle", location: null, health: "degraded", dots: [] }],
} as unknown as FleetView;
const health = {
  health: "degraded",
  slots: [
    {
      name: "display", label: "Display", impact: "degraded", quorum: 1, satisfying: 1, short: 0, spare: 0,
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

  // What is short is the server's reason (#3645), never a count made here.
  it("reads the server's reason for an incomplete system, and the slot of the system's own alarm", async () => {
    const server = serve({
      "/views/fleet": view,
      "/systems/{name}/health": {
        ...health, health: "incomplete", reason: "slot display is short 1 (never installed)",
        slots: [{ ...health.slots![0], assigned_to: [], alarms: [], satisfying: 0, short: 1 }],
        alarms: [{ id: "own", severity: "warning", message: "A slot has no spare left", raised_at: "2026-10-18T10:00:00Z", slots: [{ slot: "display" }] }],
      },
      "/systems": { systems: [] },
      "/standards": { standards: [] },
      "/severity-levels": { severity_levels: SEEDED_LEVELS },
    });
    render(() => <SystemSummary systemId={sys} />);
    await server.settle();
    const card = screen.getByTestId(`system-summary-${sys}`);
    expect(card).toHaveTextContent("slot display is short 1 (never installed)");
    expect(card).not.toHaveTextContent("slots filled");
    expect(within(card).getByText("display")).toBeTruthy();
  });
});
