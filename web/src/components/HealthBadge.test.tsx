import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import HealthBadge from "./HealthBadge";
import { type FleetHealth } from "../lib/health";
import { serve, type Table } from "../testing/server";

// The badge is the one health chip: three distinct states, each carrying the WORD,
// so the health never depends on hue alone. It reads either a health the caller
// already holds or one it fetches itself (the systems list has no bulk health read,
// so each row's badge owns its query and shares the panel's cache key).
async function mount(el: () => unknown, routes: Table = {}) {
  const server = serve(routes);
  const r = render(() => el() as never);
  await server.settle();
  return r;
}

const health = (health: string, owner: string): FleetHealth => ({
  owner,
  owner_kind: "system",
  health: health,
  slots: [],
  members: [],
  systems: [],
  transitions: [],
});

describe("HealthBadge", () => {
  it("names each health in words, not colour alone", async () => {
    for (const v of ["healthy", "degraded", "outage"]) {
      const { getByText, unmount } = await mount(() => <HealthBadge health={v} />);
      expect(getByText(v)).toBeTruthy();
      unmount();
    }
  });

  it("gives each trouble health its own semantic hue, so the two read as distinct states", async () => {
    const seen = new Set<string>();
    for (const v of ["degraded", "outage"]) {
      const { getByText, unmount } = await mount(() => <HealthBadge health={v} />);
      const cls = getByText(v).className;
      expect(cls).toMatch(/badge-(warning|error)/);
      seen.add(cls.match(/badge-(warning|error)/)![0]);
      unmount();
    }
    expect(seen.size).toBe(2); // never one accent for "not fine"
  });

  // Healthy reads green (#1067, reversing #872's grey): a grey healthy chip
  // read as the grey unknown one. Healthy wears its own class so the hue lives
  // in one place (app.css), and never the ghost chip unknown wears.
  it("draws healthy in its own green chip, never the unknown one", async () => {
    const { getByText } = await mount(() => <HealthBadge health="healthy" />);
    const cls = getByText("healthy").className;
    expect(cls).toContain("badge-healthy");
    expect(cls).not.toMatch(/badge-(success|warning|error|incomplete|ghost)/);
    expect(getByText("healthy").querySelector("svg")).toBeTruthy();
  });

  // incomplete is no longer a health: a system short of parts reads healthy,
  // with a Warning open, so the chip offers no such state (it is history only).
  it("does not offer incomplete as a health", async () => {
    const { queryByText, getByText } = await mount(() => <HealthBadge health="incomplete" />);
    expect(queryByText("incomplete")).toBeNull();
    expect(getByText("unknown")).toBeTruthy();
  });

  it("reads a system's health from the cache the panel shares", async () => {
    const { getByText } = await mount(() => <HealthBadge system="boardroom" />, {
      "/systems/{name}/health": health("outage", "boardroom"),
    });
    expect(getByText("outage")).toBeTruthy();
  });

  it("reads a location's health from its own namespace, so a shared name cannot collide", async () => {
    const { getByText } = await mount(() => <HealthBadge location="boardroom" />, {
      "/locations/{name}/health": health("degraded", "boardroom"),
    });
    expect(getByText("degraded")).toBeTruthy();
  });

  it("says unknown rather than guessing when no health has been read", async () => {
    const { getByText } = await mount(() => <HealthBadge health="" />);
    expect(getByText("unknown")).toBeTruthy();
  });

  it("renders nothing at all when quiet, so a list never flashes a column of unknowns", async () => {
    const { container } = await mount(() => <HealthBadge health="" quiet />);
    expect(container.textContent).toBe("");
  });
});
