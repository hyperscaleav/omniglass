import { describe, it, expect, afterEach, vi } from "vitest";
import { render, fireEvent, screen, waitFor, within } from "../testing/render";
import SeverityLevels from "./SeverityLevels";
import { type Me } from "../lib/auth";
import { MAJOR_LEVEL, SEEDED_LEVELS } from "../lib/testseverity";
import { componentAlarmsReadQuery } from "../lib/alarms";
import { locationHealthQuery, systemHealthQuery, systemHealthsQuery } from "../lib/health";
import { reply, serve, type Req, type Server, type Table } from "../testing/server";
import type { JSX } from "@solidjs/web";
import { SignedIn } from "../testing/signed_in";
import { fleetViewQuery } from "../lib/fleet";
import { componentsQuery } from "../lib/components";
import { eventRulesQuery } from "../lib/event_rules";
import { useRead } from "../lib/read";
import { answerConfirms } from "../lib/confirm.testkit";

// The severity levels page (#921, authored since #930): the catalog an event
// rule raises at, beside the rules. Each level shows its rank, its label in its
// own color (the same chip every alarm wears), whether it takes a component out,
// and its origin; worst first, the order an operator triages in. An operator
// level is created, edited and deleted in a Drawer; official levels stay
// read-only. A level's rank moves health fleet-wide, so a write is judged on the
// caller's all-scope permissions (fleet_permissions), like an event rule's. The
// fake server answers the catalog and takes the writes.

const owner: Me = { user: { id: "u-root", kind: "person" }, person: { username: "root" }, permissions: [">"], fleet_permissions: [">"], grants: [{ role: "owner", scope_kind: "all" }] };
const viewer: Me = { user: { id: "u-view", kind: "person" }, person: { username: "viewer" }, permissions: ["*:read"], fleet_permissions: ["*:read"], grants: [{ role: "viewer", scope_kind: "all" }] };
// Owns one location, views the fleet: severity_level:* is in its flattened set,
// but writing a level needs it on an all-scope grant, so the server refuses it.
const placeOwner: Me = {
  user: { id: "u-po", kind: "person" }, person: { username: "owner-hq" }, permissions: [">"], fleet_permissions: ["*:read"],
  grants: [{ role: "owner", scope_kind: "location", scope_id: "loc-hq" }, { role: "viewer", scope_kind: "all" }],
};

// The fake server of the page under test. A blade or a drawer reads the levels
// and who is signed in itself, and those reads answer a moment after it opens.
let page: Server;

// Every write lands in the server's calls; fail answers each write with that
// problem instead of taking it.
async function mount(me: Me = owner, levels = [...SEEDED_LEVELS, MAJOR_LEVEL], fail?: { status: number; detail: string }, extra?: () => JSX.Element, more: Table = {}) {
  const refused = () => reply({ title: "Conflict", status: fail!.status, detail: fail!.detail }, fail!.status);
  const server = serve({
    "/auth/me": me,
    "/severity-levels": { severity_levels: levels },
    "/event-rules": { event_rules: [] },
    "POST /severity-levels": fail ? refused : (req: Req) => ({ ...MAJOR_LEVEL, ...(req.body as object) }),
    "PATCH /severity-levels/{namespace}/{name}": fail ? refused : (req: Req) => ({ ...MAJOR_LEVEL, ...(req.body as object) }),
    "DELETE /severity-levels/{namespace}/{name}": fail ? refused : () => reply(null, 204),
    ...more,
  });
  const r = render(() => (
    <SignedIn>
      <SeverityLevels />
      {extra?.()}
    </SignedIn>
  ));
  await server.settle();
  page = server;
  return Object.assign(r, { server });
}

const writesOf = (server: ReturnType<typeof serve>) => server.calls.filter((c) => c.method !== "GET");

const bodyRows = () => screen.getAllByRole("row").filter((r) => r.querySelector("td"));
// Open a level's blade from its row (its label also rides the color chip).
const openLevel = (name: string) => fireEvent.click(bodyRows().find((r) => r.querySelector(`[data-severity="${name}"]`))!.querySelector("td")!);
const blade = async () => {
  const el = await waitFor(() => {
    const el = document.querySelectorAll("aside[data-blade]")[0];
    if (!el) throw new Error("no blade yet");
    return el as HTMLElement;
  });
  await page.settle();
  return el;
};
const openNew = async () => {
  fireEvent.click(screen.getByText("New severity level"));
  await page.settle();
};

describe("Severity levels page", () => {
  afterEach(() => vi.restoreAllMocks());

  it("lists every level worst first, an operator level in its ranked place", async () => {
    await mount();
    const names = bodyRows().map((r) => r.querySelector("td")!.textContent);
    expect(names.map((n) => n?.replace(/\s+/g, " "))).toEqual([
      expect.stringContaining("disaster"),
      expect.stringContaining("high"),
      expect.stringContaining("major"),
      expect.stringContaining("average"),
      expect.stringContaining("warning"),
      expect.stringContaining("info"),
    ]);
  });

  it("renders each level's label in the catalog's color, the chip an alarm wears", async () => {
    await mount();
    const row = bodyRows().find((r) => r.textContent?.includes("major"))!;
    const chip = row.querySelector('[data-severity="major"]')!;
    expect(chip.textContent).toBe("Major");
    expect(chip.classList.contains("badge-average")).toBe(true);
    const disaster = bodyRows()[0].querySelector('[data-severity="disaster"]')!;
    expect(disaster.classList.contains("badge-disaster")).toBe(true);
  });

  it("shows the rank and what an alarm at the level does to its component", async () => {
    await mount();
    const high = bodyRows().find((r) => r.querySelector('[data-severity="high"]'))!;
    expect(within(high).getByText("40")).toBeTruthy();
    expect(within(high).getByText("outage")).toBeTruthy();
    expect(within(bodyRows().find((r) => r.querySelector('[data-severity="info"]'))!).getByText("no effect")).toBeTruthy();
    const major = bodyRows().find((r) => r.querySelector('[data-severity="major"]'))!;
    expect(within(major).getByText("35")).toBeTruthy();
    expect(within(major).getByText("degrades")).toBeTruthy();
    expect(within(major).getByText("custom")).toBeTruthy();
    expect(within(high).getByText("official")).toBeTruthy();
  });

  it("offers New severity level to a caller holding severity_level:create", async () => {
    await mount();
    expect(screen.getByText("New severity level")).toBeTruthy();
  });

  it("offers no create to a reader", async () => {
    await mount(viewer);
    expect(screen.queryByText("New severity level")).toBeNull();
  });

  it("offers no level write to a caller whose severity_level permissions stop at one location", async () => {
    await mount(placeOwner);
    expect(screen.queryByText("New severity level")).toBeNull();
    openLevel("major");
    const b = await blade();
    expect(within(b).queryByText("Delete")?.closest("button")?.disabled ?? true).toBe(true);
    const editBtn = within(b).getByLabelText("Edit") as HTMLButtonElement;
    expect(editBtn.disabled).toBe(true);
    expect(editBtn.closest(".tooltip")?.getAttribute("data-tip")).toBe("Requires severity_level:update");
  });

  it("creates a level, teaching where its rank sits and what its alarms do", async () => {
    const { server } = await mount();
    await openNew();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "p2" } });
    fireEvent.input(screen.getByLabelText("Label"), { target: { value: "P2" } });
    fireEvent.change(screen.getByLabelText("Color"), { target: { value: "orange" } });
    // The preview is the chip every alarm at the level will wear.
    expect(screen.getByTestId("level-preview").classList.contains("badge-average")).toBe(true);
    expect(screen.getByTestId("level-preview").textContent).toBe("P2");
    const rank = screen.getByLabelText("Rank");
    fireEvent.input(rank, { target: { value: "33" } });
    expect(screen.getByTestId("level-place").textContent).toBe("Between Average (30) and Major (35).");
    // The picker starts at the effect the server would derive from the rank.
    expect((screen.getByTestId("level-effect") as HTMLSelectElement).value).toBe("degraded");
    fireEvent.input(rank, { target: { value: "45" } });
    expect(screen.getByTestId("level-place").textContent).toBe("Between High (40) and Disaster (50).");
    expect((screen.getByTestId("level-effect") as HTMLSelectElement).value).toBe("outage");
    const submit = screen.getByText("Create level").closest("button") as HTMLButtonElement;
    await waitFor(() => expect(submit.disabled).toBe(false));
    fireEvent.click(submit);
    await waitFor(() => expect(writesOf(server)).toHaveLength(1));
    expect(writesOf(server)[0].method).toBe("POST");
    expect(writesOf(server)[0].body).toEqual({ name: "p2", label: "P2", color: "orange", rank: 45, health_effect: "outage" });
  });

  it("refuses a rank another level holds before it sends anything", async () => {
    const { server } = await mount();
    await openNew();
    const name = await waitFor(() => screen.getByLabelText("Name") as HTMLInputElement);
    fireEvent.input(name, { target: { value: "p2" } });
    fireEvent.change(screen.getByLabelText("Color"), { target: { value: "red" } });
    fireEvent.input(screen.getByLabelText("Rank"), { target: { value: "40" } });
    expect(screen.getByText("High already holds rank 40; each level has its own.")).toBeTruthy();
    expect((screen.getByText("Create level").closest("button") as HTMLButtonElement).disabled).toBe(true);
    expect(writesOf(server)).toEqual([]);
  });

  it("edits an operator level in a Drawer, sending only what changed", async () => {
    const { server } = await mount();
    openLevel("major");
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    const label = await waitFor(() => screen.getByLabelText("Label") as HTMLInputElement);
    expect(label.value).toBe("Major");
    expect((screen.getByLabelText("Rank") as HTMLInputElement).value).toBe("35");
    fireEvent.input(label, { target: { value: "P2" } });
    fireEvent.click(screen.getByText("Save level").closest("button")!);
    await waitFor(() => expect(writesOf(server)).toHaveLength(1));
    expect(writesOf(server)[0].method).toBe("PATCH");
    expect(writesOf(server)[0].path).toMatch(/\/severity-levels\/local\/major$/);
    expect(writesOf(server)[0].body).toEqual({ label: "P2" });
    // Saving lands back on the level's blade.
    await blade();
  });

  // A rename moves the name every alarm chip and rule reads, and a re-rank can
  // move a component across the outage line: the alarm, health and fleet views
  // already cached are stale the moment the write lands.
  it("refreshes the alarm, health and fleet views on a save", async () => {
    // Each of these is on screen somewhere in the app; here one probe holds
    // them open. A save must make every one of them read again.
    const Probe = () => {
      useRead(componentAlarmsReadQuery, () => ["display-1"] as const);
      useRead(systemHealthQuery, () => ["huddle-1"] as const);
      useRead(locationHealthQuery, () => ["hq"] as const);
      useRead(systemHealthsQuery);
      useRead(fleetViewQuery);
      useRead(componentsQuery);
      useRead(eventRulesQuery);
      return null;
    };
    const reads: [string, string][] = [
      ["GET", "/components/display-1/alarms"],
      ["GET", "/systems/huddle-1/health"],
      ["GET", "/locations/hq/health"],
      ["GET", "/systems:health"],
      ["GET", "/views/fleet"],
      ["GET", "/components"],
      ["GET", "/event-rules"],
    ];
    const { server } = await mount(owner, undefined, undefined, () => <Probe />, {
      "/components/{name}/alarms": { alarms: [] },
      "/systems/{name}/health": { health: "healthy", slots: [], systems: [], transitions: [] },
      "/locations/{name}/health": { health: "healthy", slots: [], systems: [], transitions: [] },
      "/systems:health": { systems: [] },
      "/views/fleet": { locations: [], systems: [] },
      "/components": { components: [] },
    });
    const before = reads.map(([m, p]) => server.callsTo(m, p).length);
    for (const n of before) expect(n).toBeGreaterThan(0);
    openLevel("major");
    const b = await blade();
    fireEvent.click(within(b).getByText("Edit"));
    const rank = await waitFor(() => screen.getByLabelText("Rank") as HTMLInputElement);
    fireEvent.input(rank, { target: { value: "45" } });
    fireEvent.click(screen.getByText("Save level").closest("button")!);
    await blade();
    for (const [i, [m, p]] of reads.entries()) await waitFor(() => expect(server.callsTo(m, p).length, p).toBeGreaterThan(before[i]));
  });

  it("keeps an official level read-only: the pair greys with the official reason", async () => {
    await mount();
    openLevel("high");
    const b = await blade();
    expect(within(b).getByTestId("footer-note").textContent).toBe("Official, read-only");
    expect(within(b).queryByLabelText("Edit")).toBeNull();
    expect(within(b).queryByText("Delete")).toBeNull();
  });

  it("greys an operator level's Edit for a reader with what it needs", async () => {
    await mount(viewer);
    openLevel("major");
    const b = await blade();
    const editBtn = within(b).getByLabelText("Edit") as HTMLButtonElement;
    expect(editBtn.disabled).toBe(true);
    expect(editBtn.closest(".tooltip")?.getAttribute("data-tip")).toBe("Requires severity_level:update");
  });

  it("deletes an operator level after a confirmation", async () => {
    const ask = answerConfirms(true);
    const { server } = await mount();
    openLevel("major");
    const b = await blade();
    fireEvent.click(within(b).getByText("Delete"));
    await waitFor(() => expect(writesOf(server)).toHaveLength(1));
    expect(ask.mock.calls[0][0]).toMatch(/an alarm or a rule still names it/);
    expect(writesOf(server)[0].method).toBe("DELETE");
    expect(writesOf(server)[0].path).toMatch(/\/severity-levels\/local\/major$/);
  });

  it("says why the server refused a delete: a level in use stays", async () => {
    answerConfirms(true);
    await mount(owner, undefined, { status: 409, detail: "an alarm or an event rule still names this severity level" });
    openLevel("major");
    const b = await blade();
    fireEvent.click(within(b).getByText("Delete"));
    expect(await within(b).findByText(/still names this severity level/)).toBeTruthy();
  });
});

describe("saving a severity level (#4182)", () => {
  it("sends nothing when nothing changed", async () => {
    const { server } = await mount();
    openLevel("major");
    fireEvent.click(within(await blade()).getByText("Edit"));
    await waitFor(() => screen.getByLabelText("Label"));
    fireEvent.click(screen.getByText("Save level").closest("button")!);
    await server.settle();
    expect(writesOf(server)).toEqual([]);
  });
});
