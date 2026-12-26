import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import SnoozeButton, { SnoozedBadge, SNOOZE_TIP } from "./SnoozeButton";
import { type Me } from "../lib/auth";
import { snoozedUntilWords, timelineWhat } from "../lib/alarms";
import { tipOf } from "../test-tip";
import { reply, serve, type Table } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";
import AcknowledgeButton from "./AcknowledgeButton";
import { componentHealthsQuery } from "../lib/health";
import { useRead } from "../lib/read";

// The snooze control (#1318): a menu of durations on an unsnoozed alarm, an
// Unsnooze on a snoozed one, nothing for a caller without alarm:snooze, and a
// badge every reader sees. Each test mounts the control twice for one alarm,
// as the component blade does (its Alarms box and its alarms panel), on two
// surfaces.
const operator: Me = { user: { id: "p", kind: "person" }, permissions: ["alarm:snooze"], grants: [] };
const viewer: Me = { user: { id: "v", kind: "person" }, permissions: ["alarm:read"], grants: [] };

// The clock stands still (#3499), so a snooze deadline one hour out is exactly one hour out.
freezeClock();

async function mount(me: Me, alarm: { id: string; snoozed_until?: string; snoozed_by?: string }, routes: Table = {}) {
  const server = serve({
    "/auth/me": me,
    "POST /components/{name}/alarms/{id}:snooze": { id: "a-1" },
    "POST /components/{name}/alarms/{id}:unsnooze": { id: "a-1" },
    ...routes,
  });
  const r = render(() => (
    <>
      <SnoozeButton componentId="disp-1" alarm={alarm} surface="a" />
      <SnoozeButton componentId="disp-1" alarm={alarm} surface="b" />
      <SnoozedBadge alarm={alarm} />
    </>
  ));
  await server.settle();
  return { ...r, server };
}

describe("SnoozeButton", () => {
  afterEach(() => vi.restoreAllMocks());

  it("snoozes the alarm for the chosen duration, and teaches how a snooze differs", async () => {
    const { getAllByRole, server } = await mount(operator, { id: "a-1" });
    const trigger = getAllByRole("button", { name: /Snooze/ })[0];
    expect(await tipOf(trigger)).toBe(SNOOZE_TIP);
    expect(SNOOZE_TIP).toMatch(/acknowledging/);
    expect(SNOOZE_TIP).toMatch(/opting out/);
    expect(SNOOZE_TIP).toMatch(/pausing a rule/);
    fireEvent.click(trigger);
    await screen.findByRole("button", { name: "1 hour" });
    await new Promise((r) => setTimeout(r, 100));
    // One menu, the one clicked: the other mount of the same alarm stays shut.
    expect(screen.getAllByRole("button", { name: "1 hour" })).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "1 hour" }));
    const snoozes = () => server.callsTo("POST", "/components/disp-1/alarms/a-1:snooze");
    await waitFor(() => expect(snoozes()).toHaveLength(1));
    expect(snoozes()[0].body).toEqual({ duration: "1h" });
  });

  // Only the menu shows once it is open: the tip would sit over it (#3901).
  it("closes the tip when the menu opens", async () => {
    const { getAllByRole } = await mount(operator, { id: "a-tip" });
    const trigger = getAllByRole("button", { name: /Snooze/ })[0];
    expect(await tipOf(trigger)).toBe(SNOOZE_TIP);
    fireEvent.click(trigger);
    await screen.findByRole("button", { name: "1 hour" });
    await waitFor(() => expect(screen.queryByRole("tooltip")).toBeNull());
    // Nor does hovering the button again bring it back over the menu.
    fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
    fireEvent.focus(trigger);
    await new Promise((r) => setTimeout(r, 300));
    expect(screen.queryByRole("tooltip")).toBeNull();
  });

  it("ends a snooze early, and the badge names who set it", async () => {
    const until = ago(-3_600_000);
    const { getAllByRole, getByText, server } = await mount(operator, { id: "a-1", snoozed_until: until, snoozed_by: "jordan" });
    expect(await tipOf(getByText(snoozedUntilWords(until)))).toMatch(/snoozed by jordan/);
    fireEvent.click(getAllByRole("button", { name: "Unsnooze" })[0]);
    await waitFor(() => expect(server.callsTo("POST", "/components/disp-1/alarms/a-1:unsnooze")).toHaveLength(1));
  });

  // The Relationships tab asks for the health of a platform by name, since the fleet view
  // has no dot for it, so the writes that refresh the fleet view refresh that read too (#4036).
  it.each([
    ["snoozing", "Unsnooze", { id: "a-1", snoozed_until: ago(-3_600_000), snoozed_by: "jordan" }],
    ["acknowledging", "Acknowledge", { id: "a-1" }],
  ])("reads the health asked for by name again after %s", async (_what, name, alarm) => {
    const server = serve({
      "/auth/me": { ...operator, permissions: [">"] },
      "/components:health": { components: [{ component: "disp-1", health: "outage" }] },
      "POST /components/{name}/alarms/{id}:unsnooze": { id: "a-1" },
      "POST /components/{name}/alarms/{id}:acknowledge": { id: "a-1" },
    });
    const Page = () => {
      const healths = useRead(componentHealthsQuery, () => ["disp-1"] as const);
      return (
        <>
          <p>{healths.data?.get("disp-1")}</p>
          <SnoozeButton componentId="disp-1" alarm={alarm} surface="a" />
          <AcknowledgeButton componentId="disp-1" alarm={alarm} />
        </>
      );
    };
    render(() => <Page />);
    await screen.findByText("outage");
    expect(server.callsTo("GET", "/components:health")).toHaveLength(1);
    fireEvent.click(await screen.findByRole("button", { name }));
    await waitFor(() => expect(server.callsTo("GET", "/components:health")).toHaveLength(2));
  });

  it("offers a viewer no control, and still shows the snooze", async () => {
    const until = ago(-3_600_000);
    const { queryByRole, getByText } = await mount(viewer, { id: "a-1", snoozed_until: until });
    expect(queryByRole("button", { name: /snooze/i })).toBeNull();
    expect(getByText(snoozedUntilWords(until))).toBeTruthy();
  });
});

describe("snooze words", () => {
  it("words a deadline today as a time and a later one with its day", () => {
    const now = new Date(2026, 9, 29, 9, 0).getTime();
    expect(snoozedUntilWords(new Date(2026, 9, 29, 14, 30).toISOString(), now)).toMatch(/^snoozed until \d/);
    expect(snoozedUntilWords(new Date(2026, 10, 2, 14, 30).toISOString(), now)).toMatch(/^snoozed until \D/);
  });

  it("words the snooze audit lines on the timeline", () => {
    expect(timelineWhat({ kind: "audit", what: "snooze" })).toBe("snoozed");
    expect(timelineWhat({ kind: "audit", what: "unsnooze" })).toBe("unsnoozed");
    expect(timelineWhat({ kind: "audit", what: "snooze-end" })).toBe("snooze ended");
  });
});

describe("SnoozeButton errors", () => {
  afterEach(() => vi.restoreAllMocks());

  it("says a refused snooze where the operator is looking, not only in a tooltip", async () => {
    const until = ago(-3_600_000);
    const { getAllByRole, findByRole } = await mount(operator, { id: "a-2", snoozed_until: until }, {
      "POST /components/{name}/alarms/{id}:unsnooze": () => reply({ title: "Forbidden", status: 403, detail: "forbidden" }, 403),
    });
    fireEvent.click(getAllByRole("button", { name: "Unsnooze" })[0]);
    const alert = await findByRole("alert");
    // One short line with Retry; the server's detail rides in the tooltip, never the row (#2441).
    expect(alert.textContent).toMatch(/could not end the snooze/i);
    expect(await tipOf(alert)).toMatch(/forbidden/i);
  });

  // The failure line outlives a list poll (it is held outside the row), so the
  // write Retry replays must too: a row rebuilt by a poll still retries.
  it("retries a failed write after the row is rebuilt, as a poll rebuilds it", async () => {
    const failing = { "POST /components/{name}/alarms/{id}:unsnooze": () => reply({ title: "Bad", status: 500, detail: "boom" }, 500) };
    const until = ago(-3_600_000);
    const alarm = { id: "a-retry", snoozed_until: until };
    const first = await mount(operator, alarm, failing);
    fireEvent.click(first.getAllByRole("button", { name: "Unsnooze" })[0]);
    await first.findAllByRole("alert");
    first.unmount();
    const second = await mount(operator, alarm, failing);
    expect(second.server.callsTo("POST", "/components/disp-1/alarms/a-retry:unsnooze")).toHaveLength(0);
    fireEvent.click((await second.findAllByRole("button", { name: "Retry" }))[0]);
    await waitFor(() => expect(second.server.callsTo("POST", "/components/disp-1/alarms/a-retry:unsnooze").length).toBeGreaterThan(0));
  });
});

describe("SnoozedBadge (#2426)", () => {
  it("keeps its words on one line inside the pill, however long the deadline reads", () => {
    const { getByText } = render(() => <SnoozedBadge alarm={{ id: "a-1", snoozed_until: "2026-11-24T14:30:00Z" }} />);
    const pill = getByText(/snoozed until/);
    expect(pill.className).toContain("whitespace-nowrap");
    expect(pill.className).toContain("h-auto");
  });
});
