import { uuidFor } from "../lib/testids";
import { describe, it, expect, vi, afterEach, beforeEach } from "vitest";
import { render, fireEvent, waitFor, within } from "../testing/render";
import { QueryClient, QueryClientProvider } from "@tanstack/solid-query";
import AlarmsPanel from "./AlarmsPanel";
import { componentAlarmsKey, type Alarm } from "../lib/alarms";
import { MAJOR_LEVEL, SEEDED_LEVELS, seedSeverityLevels } from "../lib/testseverity";
import type { SeverityLevel } from "../lib/severity";
import { ME_KEY, type Me } from "../lib/auth";
import { pendingTriage, requestTriage } from "../lib/handover";
import { tipOf } from "../test-tip";

// The alarms panel is where fleet health starts: an alarm on this component
// that impairs its own health wholesale (#626). Rows are seeded into the query
// cache so no server is needed; the raise / clear writes are faked where a test
// drives one.
const ago = (ms: number) => new Date(Date.now() - ms).toISOString();

const alarms: Alarm[] = [
  {
    id: "a-1",
    owner_kind: "component",
    component: "disp-1",
    component_id: uuidFor("disp-1"),
    severity: "warning",
    message: "Lamp hours exceeded",
    dedup_key: "test.condition",
    raised_at: ago(2 * 3_600_000),
    active: true,
    acknowledged: true,
    acknowledged_at: ago(90 * 60_000),
    acknowledged_by: "jordan",
    raised_by_rule: "lamp-life",
    raised_by_rule_id: uuidFor("rule-lamp-life"),
  },
  {
    id: "a-2",
    owner_kind: "component",
    component: "disp-1",
    component_id: uuidFor("disp-1"),
    severity: "high",
    message: "HDMI board failed",
    dedup_key: "test.condition",
    raised_at: ago(3_600_000),
    active: true,
    acknowledged: false,
  },
  {
    id: "a-0",
    owner_kind: "component",
    component: "disp-1",
    component_id: uuidFor("disp-1"),
    severity: "info",
    message: "Firmware mismatch",
    dedup_key: "test.condition",
    raised_at: ago(48 * 3_600_000),
    cleared_at: ago(24 * 3_600_000),
    active: false,
    acknowledged: false,
  },
];

function json(body: unknown, status = 200, type = "application/json") {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": type } });
}

function mount(opts: { rows?: Alarm[]; canUpdate?: boolean; canAcknowledge?: boolean; canSnooze?: boolean; levels?: SeverityLevel[]; me?: Me } = {}) {
  const qc = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity, retry: false } } });
  // The signed-in person; a default with no permissions keeps useMe from fetching.
  qc.setQueryData([...ME_KEY], opts.me ?? { user: { id: "u-0", kind: "person" }, person: { username: "op" }, permissions: [], grants: [] });
  qc.setQueryData([...componentAlarmsKey("disp-1")], opts.rows ?? alarms);
  seedSeverityLevels(qc, opts.levels ?? SEEDED_LEVELS);
  return render(() => (
    <QueryClientProvider client={qc}>
      <AlarmsPanel
        component="disp-1"
        canUpdate={opts.canUpdate ?? true}
        canAcknowledge={opts.canAcknowledge ?? true}
        canSnooze={opts.canSnooze}
      />
    </QueryClientProvider>
  ));
}

// A busy machine stalls a test for seconds, so every wait gets a generous
// budget (the default is 1s). The first test also pays for the cold start of
// the whole panel, so it gets the longest limit. A wait that succeeds returns
// at once, so a big budget costs nothing when the machine is quiet.
const WAIT = { timeout: 5_000 };
const SLOW_TEST = 20_000;

const alarmRow = (label: HTMLElement) => label.closest("div.flex-col") as HTMLElement;

describe("AlarmsPanel", () => {
  // The clock stands still, so "2m 14s ago" is exact however long a busy
  // machine takes to render. Only Date is frozen: the timers stay real.
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date());
  });
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it("opens an alarm's timeline in place as a disclosure: its events and audit rows, oldest first, each aged to the second", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      expect(req.url).toContain("/components/disp-1/alarms/a-1:timeline");
      return json({
        component: "disp-1",
        alarm_id: "a-1",
        entries: [
          { at: ago(2 * 3_600_000 + 14_000), kind: "event", what: "rule-fired", rule: "lamp-life", instance: "lamp", message: "Lamp hours exceeded" },
          { at: ago(2 * 3_600_000 + 14_000), kind: "audit", what: "raise", rule: "lamp-life", message: "Lamp hours exceeded" },
          { at: ago(134_000), kind: "audit", what: "acknowledge", actor: "jordan" },
        ],
      });
    });
    const { getByText, getByRole } = mount();
    // Named by what the alarm says, not by its uuid.
    const toggle = getByRole("button", { name: "Timeline of Lamp hours exceeded" });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(toggle.hasAttribute("aria-pressed")).toBe(false);
    fireEvent.click(toggle);
    const list = await waitFor(() => getByRole("list", { name: "Timeline of Lamp hours exceeded" }), WAIT);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    const controls = toggle.getAttribute("aria-controls")!;
    expect(controls).toBeTruthy();
    expect(document.getElementById(controls)?.contains(list)).toBe(true);
    const items = within(list).getAllByRole("listitem").map((li) => li.textContent ?? "");
    expect(items).toHaveLength(3);
    expect(items[0]).toContain("rule-fired");
    expect(items[0]).toContain("rule lamp-life");
    expect(items[0]).toContain("Lamp hours exceeded");
    expect(items[0]).toMatch(/2h 0m ago/);
    expect(items[1]).toContain("raised");
    expect(items[2]).toContain("acknowledged");
    expect(items[2]).toContain("jordan");
    expect(items[2]).toMatch(/2m 14s ago/);
    expect(fetchSpy).toHaveBeenCalledTimes(1);
    fireEvent.click(toggle);
    await waitFor(() => expect(() => getByRole("list", { name: "Timeline of Lamp hours exceeded" })).toThrow(), WAIT);
    expect(getByText("Lamp hours exceeded")).toBeTruthy();
  }, SLOW_TEST);

  it("refreshes an open timeline when the alarm is acknowledged, so the line appears at once", async () => {
    let acked = false;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST" && req.url.includes(":acknowledge")) {
        acked = true;
        return json({ ...alarms[1], acknowledged: true, acknowledged_by: "jordan", acknowledged_at: ago(0) });
      }
      if (req.url.includes(":timeline")) {
        const entries = [{ at: ago(3_600_000), kind: "audit", what: "raise", actor: "sam", message: "HDMI board failed" }];
        if (acked) entries.push({ at: ago(0), kind: "audit", what: "acknowledge", actor: "jordan", message: "" });
        return json({ component: "disp-1", alarm_id: "a-2", entries });
      }
      return json({ component: "disp-1", alarms });
    });
    const { getByRole, getAllByText } = mount();
    fireEvent.click(getByRole("button", { name: "Timeline of HDMI board failed" }));
    const list = await waitFor(() => getByRole("list", { name: "Timeline of HDMI board failed" }), WAIT);
    expect(within(list).getAllByRole("listitem")).toHaveLength(1);
    fireEvent.click(within(alarmRow(getAllByText("HDMI board failed")[0])).getByRole("button", { name: "Acknowledge" }));
    await waitFor(() => expect(within(getByRole("list", { name: "Timeline of HDMI board failed" })).getAllByRole("listitem")).toHaveLength(2), WAIT);
  }, SLOW_TEST);

  it("lists an active alarm with its severity and message", () => {
    const { getByText } = mount();
    const row = alarmRow(getByText("HDMI board failed"));
    expect(within(row).getByText("High")).toBeTruthy();
    expect(within(row).getByText(/raised 1h ago/)).toBeTruthy();
  });

  // One click hands omnibot the alarm to troubleshoot (#2164): each active
  // row offers it to a person who may ask omnibot, by component and rule.
  it("offers each active alarm to omnibot to troubleshoot, for a person who may ask it", () => {
    const asker: Me = { user: { id: "u-1", kind: "person" }, person: { username: "jo" }, permissions: ["assistant:use"], grants: [] };
    const { getByText, getAllByRole } = mount({ me: asker });
    expect(getAllByRole("button", { name: /with omnibot$/ })).toHaveLength(2);
    expect(within(alarmRow(getByText("Firmware mismatch"))).queryByRole("button", { name: /with omnibot$/ })).toBeNull();
    fireEvent.click(within(alarmRow(getByText("Lamp hours exceeded"))).getByRole("button", { name: "Troubleshoot Lamp hours exceeded with omnibot" }));
    expect(pendingTriage()).toEqual({ kind: "alarm", ref: "disp-1/lamp-life" });
    requestTriage(undefined);
  });

  it("offers no troubleshooting to a person who may not ask omnibot", () => {
    const reader: Me = { user: { id: "u-2", kind: "person" }, person: { username: "lee" }, permissions: ["component:read"], grants: [] };
    const { queryAllByRole } = mount({ me: reader });
    expect(queryAllByRole("button", { name: /with omnibot$/ })).toHaveLength(0);
  });

  it("names the event rule that raised an alarm, and says nothing for one an operator raised", () => {
    const { getByText } = mount();
    expect(within(alarmRow(getByText("Lamp hours exceeded"))).getByText(/by rule/).textContent).toContain("lamp-life");
    expect(within(alarmRow(getByText("HDMI board failed"))).queryByText(/by rule/)).toBeNull();
  });

  it("puts the worst alarm first, since that is the one that explains the room", () => {
    const { getAllByText } = mount();
    const messages = getAllByText(/HDMI board failed|Lamp hours exceeded/).map((e) => e.textContent);
    expect(messages).toEqual(["HDMI board failed", "Lamp hours exceeded"]);
  });

  // How long it lasted (#2426), the same reading the alarms page gives.
  it("says how long a cleared alarm was raised", () => {
    const { getByRole } = mount();
    const group = getByRole("group", { name: /recently cleared/i });
    expect(within(group).getByTestId("alarm-duration")).toHaveTextContent("1d");
    expect(within(group).getByText(/lasted/)).toBeTruthy();
  });

  // Clearing keeps the row: what was wrong, and when, outlives the fix.
  it("keeps a cleared alarm in its own group rather than dropping it", () => {
    const { getByRole } = mount();
    const group = getByRole("group", { name: /recently cleared/i });
    expect(within(group).getByText("Firmware mismatch")).toBeTruthy();
    expect(within(group).getByText(/cleared 1d ago/)).toBeTruthy();
  });

  it("says plainly that nothing is wrong when there is no active alarm", () => {
    const { getByText } = mount({ rows: [] });
    expect(getByText(/this component has no active alarm/i)).toBeTruthy();
  });

  it("raises an alarm with its severity and message", async () => {
    let post: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST") { post = req.clone(); return json(alarms[1], 201); }
      return json({ component: "disp-1", alarms });
    });

    const { getByLabelText, getByText } = mount();
    fireEvent.change(getByLabelText("Alarm severity"), { target: { value: "high" } });
    fireEvent.input(getByLabelText("Alarm message"), { target: { value: "Fan seized" } });
    fireEvent.click(getByText("Raise alarm"));

    await waitFor(() => expect(post).toBeTruthy(), WAIT);
    expect(post!.url).toContain("/components/disp-1/alarms");
    expect(JSON.parse(await post!.text())).toEqual({
      severity: "high",
      message: "Fan seized",
    });
  });

  it("clears an alarm through the component's alarm route", async () => {
    let del: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "DELETE") { del = req.clone(); return new Response(null, { status: 204 }); }
      return json({ component: "disp-1", alarms });
    });

    const { getByLabelText } = mount();
    fireEvent.click(getByLabelText("Clear alarm a-2"));

    await waitFor(() => expect(del).toBeTruthy(), WAIT);
    expect(del!.url).toContain("/components/disp-1/alarms/a-2");
  });

  // The server's refusal is shown as sent, never swallowed into a generic line.
  it("surfaces the server's refusal verbatim", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST") {
        return json({ title: "Unprocessable Entity", status: 422, detail: "unknown severity level \"bogus\"" }, 422, "application/problem+json");
      }
      return json({ component: "disp-1", alarms });
    });

    const { getByText, getAllByRole, queryByText } = mount();
    fireEvent.click(getByText("Raise alarm"));

    const alert = await waitFor(() => getAllByRole("alert")[0], WAIT);
    expect(alert.textContent).toBe("unknown severity level \"bogus\"");
    expect(queryByText("The operation failed.")).toBeNull();
  });

  // The page is read-only in view mode: the raise form and the clear affordance
  // appear only when the caller is in edit mode AND holds component:update.
  it("shows no raise or clear control when the caller cannot update the component", () => {
    const { getByText, queryByText, queryByLabelText } = mount({ canUpdate: false });
    expect(getByText("HDMI board failed")).toBeTruthy(); // the read still renders
    expect(queryByLabelText("Alarm severity")).toBeNull();
    expect(queryByLabelText("Alarm message")).toBeNull();
    expect(queryByText("Raise alarm")).toBeNull();
    expect(queryByLabelText("Clear alarm a-2")).toBeNull();
  });

  // The acknowledgement. It is a fact about a PERSON, orthogonal to whether the
  // alarm is still raised, so the panel has to say both things at once.
  it("marks an alarm nobody has looked at, and names whoever looked at the others", () => {
    const { getByText } = mount();
    const unseen = alarmRow(getByText("HDMI board failed"));
    expect(within(unseen).getByText("unacknowledged")).toBeTruthy();
    const seen = alarmRow(getByText("Lamp hours exceeded"));
    expect(within(seen).getByText(/seen by jordan/)).toBeTruthy();
    expect(within(seen).queryByText("unacknowledged")).toBeNull();
  });

  // The queue an operator actually works, at a glance: raised, and unseen. The
  // acknowledged-but-still-raised alarm is deliberately not in it, which is the
  // whole point of the two facts being independent.
  it("counts only the raised alarms nobody has looked at", async () => {
    const { getByText } = mount();
    const chip = getByText("1 unacknowledged");
    expect(await tipOf(chip)).toMatch(/nobody has recorded seeing it yet/i);
  });

  it("shows no unacknowledged counter once every raised alarm has been seen", () => {
    const seenRows = alarms.map((a) => ({ ...a, acknowledged: true, acknowledged_by: "jordan" }));
    const { queryByText } = mount({ rows: seenRows });
    expect(queryByText(/unacknowledged/)).toBeNull();
  });

  it("acknowledges through the alarm's own custom method", async () => {
    let post: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST") { post = req.clone(); return json({ ...alarms[1], acknowledged: true }); }
      return json({ component: "disp-1", alarms });
    });

    const { getByText } = mount();
    fireEvent.click(within(alarmRow(getByText("HDMI board failed"))).getByRole("button", { name: "Acknowledge" }));

    await waitFor(() => expect(post).toBeTruthy(), WAIT);
    expect(post!.url).toContain("/components/disp-1/alarms/a-2:acknowledge");
  });

  // Acknowledging is NOT an edit of the component, so it is not behind edit mode:
  // the server gates it on its own permission with its own scope, and edit mode
  // exists to guard the component's own data (ADR-0109).
  it("offers the acknowledgement outside edit mode, and only to a caller that holds it", () => {
    const viewing = mount({ canUpdate: false });
    expect(viewing.getByRole("button", { name: "Acknowledge" })).toBeTruthy();
    expect(viewing.queryByLabelText("Clear alarm a-2")).toBeNull();
    viewing.unmount();

    const uncapable = mount({ canAcknowledge: false });
    expect(uncapable.queryByRole("button", { name: "Acknowledge" })).toBeNull();
    // The indicator is a READ, so it stays: a caller who cannot acknowledge can
    // still see that nobody has.
    expect(uncapable.getByText("unacknowledged")).toBeTruthy();
  });

  // An alarm that came and went with nobody looking is the one worth spotting in
  // the history, so the cleared group says so rather than staying silent.
  it("says when a cleared alarm was never acknowledged", () => {
    const { getByRole } = mount();
    const group = getByRole("group", { name: /recently cleared/i });
    expect(within(group).getByText(/never acknowledged/)).toBeTruthy();
  });

  // Severity is the catalog's (#917): the form lists its levels least to most
  // severe, shows each label with what it does, and sends the name.
  it("offers the catalog's levels, labelled, least to most severe", () => {
    const { getByLabelText } = mount();
    const options = [...(getByLabelText("Alarm severity") as HTMLSelectElement).options];
    expect(options.map((o) => o.value)).toEqual(["info", "warning", "average", "high", "disaster"]);
    expect(options.map((o) => o.textContent)).toEqual([
      "Info (does not affect health)",
      "Warning (degrades it, still working)",
      "Average (degrades it, still working)",
      "High (takes this component out)",
      "Disaster (takes this component out)",
    ]);
  });

  it("raises at the least severe level when nobody picks one", async () => {
    let post: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST") { post = req.clone(); return json(alarms[0], 201); }
      return json({ component: "disp-1", alarms });
    });
    const { getByText } = mount();
    fireEvent.click(getByText("Raise alarm"));
    await waitFor(() => expect(post).toBeTruthy(), WAIT);
    expect(JSON.parse(await post!.text()).severity).toBe("info");
  });

  it("offers, renders and sorts an operator-defined level by the catalog alone", async () => {
    let post: Request | undefined;
    vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const req = input as Request;
      if (req.method === "POST") { post = req.clone(); return json(alarms[0], 201); }
      return json({ component: "disp-1", alarms });
    });
    const rows: Alarm[] = [
      { ...alarms[0], id: "a-avg", severity: "average", message: "Fan noisy", raised_at: ago(60_000) },
      { ...alarms[0], id: "a-maj", severity: "major", message: "Fan failing", raised_at: ago(3_600_000) },
    ];
    const { getByLabelText, getByText, getAllByText } = mount({ rows, levels: [...SEEDED_LEVELS, MAJOR_LEVEL] });
    const options = [...(getByLabelText("Alarm severity") as HTMLSelectElement).options].map((o) => o.value);
    expect(options).toEqual(["info", "warning", "average", "major", "high", "disaster"]);
    expect(getByText("Major").classList.contains("badge-average")).toBe(true);
    expect(getAllByText(/Fan failing|Fan noisy/).map((e) => e.textContent)).toEqual(["Fan failing", "Fan noisy"]);

    fireEvent.change(getByLabelText("Alarm severity"), { target: { value: "major" } });
    fireEvent.click(getByText("Raise alarm"));
    await waitFor(() => expect(post).toBeTruthy(), WAIT);
    expect(JSON.parse(await post!.text()).severity).toBe("major");
  });

  it("shows a snoozed alarm on every row of it, active or cleared, and offers Snooze only with alarm:snooze (#1318)", () => {
    const until = new Date(Date.now() + 3_600_000).toISOString();
    const rows = alarms.map((a) => (a.id === "a-1" || a.id === "a-0" ? { ...a, snoozed_until: until, snoozed_by: "jordan" } : a));
    const viewer = mount({ rows, canSnooze: false });
    expect(viewer.getAllByText(/^snoozed until/)).toHaveLength(2);
    expect(viewer.queryByRole("button", { name: /snooze/i })).toBeNull();
    viewer.unmount();
    const op = mount({ rows, canSnooze: true });
    // The snoozed rows end the snooze; the unsnoozed active one offers it.
    expect(op.getAllByRole("button", { name: /^Unsnooze/ })).toHaveLength(2);
    expect(op.getAllByRole("button", { name: /^Snooze/ })).toHaveLength(1);
  });

  // The row reads "what this alarm is" then "what you can do": the controls
  // sit in one group that never splits, apart from the text line (#2288).
  it("groups an alarm's actions in one container, apart from its text", () => {
    const asker: Me = { user: { id: "u-1", kind: "person" }, person: { username: "jo" }, permissions: ["assistant:use"], grants: [] };
    const { getByText } = mount({ me: asker, canSnooze: true });
    for (const msg of ["HDMI board failed", "Firmware mismatch"]) {
      const row = alarmRow(getByText(msg));
      const group = row.querySelector('[data-alarm-actions]') as HTMLElement;
      expect(group).toBeTruthy();
      expect(group.className).toContain("items-center");
      expect(group.className).toContain("shrink-0");
      expect(group.contains(getByText(msg))).toBe(false);
      expect(within(group).getByRole("button", { name: /^Snooze/ })).toBeTruthy();
      expect(within(group).getByRole("button", { name: /timeline/i })).toBeTruthy();
    }
    const active = alarmRow(getByText("HDMI board failed")).querySelector("[data-alarm-actions]") as HTMLElement;
    expect(within(active).getByRole("button", { name: /^Acknowledge/ })).toBeTruthy();
    expect(within(active).getByRole("button", { name: /with omnibot$/ })).toBeTruthy();
  });

  // A failed Acknowledge or Snooze floats its one line under the group: no
  // ancestor up to the panel may clip it (overflow-hidden on the list swallowed
  // the line under the last row).
  it("leaves a failed action's line unclipped by the alarm list", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation(async () => json({ title: "Bad", detail: "boom" }, 500));
    const { getAllByRole, findByRole, container } = mount();
    fireEvent.click(getAllByRole("button", { name: "Acknowledge" })[0]);
    const alert = await findByRole("alert", {}, WAIT);
    for (let n: HTMLElement | null = alert; n && n !== container; n = n.parentElement) {
      expect(n.className).not.toContain("overflow-hidden");
    }
  });
});
