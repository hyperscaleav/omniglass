import "@testing-library/jest-dom/vitest";
import { describe, it, expect } from "vitest";
import { createSignal } from "solid-js";
import { render, screen, fireEvent, within, cleanup } from "../testing/render";
import AlarmRows, { createFolds, type RowAlarm } from "./AlarmRows";
import { groupByCause } from "../lib/caused";
import { SEEDED_LEVELS } from "../lib/testseverity";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { serve } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";

// The rows every alarm list draws (#3671): one line each, and what an alarm
// caused folded under it.
freezeClock();

const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, person: { username: "ada" }, permissions, grants: [] });
const OPERATOR = ["alarm:acknowledge", "alarm:snooze"];
const row = (id: string, over: Partial<RowAlarm> = {}): RowAlarm => ({
  id, severity: "average", message: `${id} is wrong`, raisedAt: ago(42 * 60_000), component: `${id}-1`, componentId: uuidFor(id),
  acknowledged: false, caused: false, root: null, ...over,
});
const causedBy = (root: string, over: Partial<RowAlarm> = {}): Partial<RowAlarm> => ({
  caused: true, root: { id: root, component: `${root}-1`, component_id: uuidFor(root), message: `${root} is wrong`, raised_at: ago(0) }, ...over,
});

async function mount(list: RowAlarm[], who = me(OPERATOR), causeName = false) {
  const server = serve({ "/auth/me": who, "/severity-levels": { severity_levels: SEEDED_LEVELS } });
  const opened: string[] = [];
  const [alarms, setAlarms] = createSignal(list);
  render(() => {
    const folds = createFolds();
    return <AlarmRows groups={groupByCause(alarms())} folds={folds} now={Date.now()} on={(a) => <span>{a.component}</span>} onOpen={(a) => opened.push(a.id)} surface="test" causeName={causeName} />;
  });
  await server.settle();
  return { opened, setAlarms };
}
const ids = () => screen.getAllByTestId("alarm-row").map((r) => r.getAttribute("data-alarm"));
const rowOf = (id: string) => document.querySelector<HTMLElement>(`[data-alarm="${id}"]`)!;

describe("AlarmRows", () => {
  it("names what a system's alarm is about, except under its cause, which is named right above", async () => {
    await mount([
      row("dropped", { message: "A service this system needs no longer lists it", members: "UCC Platform" }),
      row("dead", { severity: "high" }),
      row("system", { message: "A component this system needs is down", members: "Main Display", ...causedBy("dead") }),
    ]);
    expect(within(rowOf("dropped")).getByTestId("alarm-message").textContent).toBe("A service this system needs no longer lists it\u00a0on UCC Platform");
    // A narrow row has room for the name on the line below.
    expect(within(rowOf("dropped")).getByTestId("alarm-on").textContent).toBe("dropped-1 · UCC Platform");
    await fireEvent.click(screen.getByRole("button", { name: /caused 1 alarm/ }));
    expect(within(rowOf("system")).getByTestId("alarm-message").textContent).toBe("A component this system needs is down");
    expect(within(rowOf("system")).getByTestId("alarm-on").textContent).toBe("system-1");
  });

  it("says what is wrong, what it is on and how old it is, on one line with its two buttons", async () => {
    await mount([row("codec", { severity: "high", message: "No signal", instance: "http" })]);
    const r = rowOf("codec");
    expect(within(r).getByText("High")).toBeInTheDocument();
    expect(within(r).getByTestId("alarm-message")).toHaveTextContent("No signal on http");
    expect(within(r).getByTestId("alarm-on")).toHaveTextContent("codec-1");
    expect(within(r).getByTestId("alarm-raised")).toHaveTextContent(/^42m$/);
    expect(within(r).getByRole("button", { name: "Acknowledge No signal" })).toBeInTheDocument();
    expect(within(r).getByRole("button", { name: "Snooze No signal" })).toBeInTheDocument();
  });

  it("keeps the place of a button an alarm does not have, so the rows line up", async () => {
    await mount([row("a", { acknowledged: true, acknowledgedBy: "ada" }), row("b")]);
    const places = (id: string) => within(rowOf(id)).getByTestId("alarm-controls").querySelectorAll("[data-slot]").length;
    expect([places("a"), places("b")]).toEqual([2, 2]);
    expect(within(rowOf("a")).queryByRole("button", { name: /^Acknowledge/ })).toBeNull();
    expect(within(rowOf("a")).getAllByRole("img", { name: "Acknowledged by ada" }).length).toBeGreaterThan(0);
  });

  it("shows a viewer who acknowledged and no buttons", async () => {
    await mount([row("a", { acknowledged: true, acknowledgedBy: "ada" })], me([]));
    expect(within(rowOf("a")).getByTestId("alarm-controls").querySelectorAll("button")).toHaveLength(0);
    expect(within(rowOf("a")).getAllByRole("img", { name: "Acknowledged by ada" }).length).toBeGreaterThan(0);
  });

  it("tags a snoozed alarm", async () => {
    await mount([row("a", { snoozedUntil: ago(-3_600_000), snoozedBy: "ada" })]);
    expect(within(rowOf("a")).getByText("snoozed")).toBeInTheDocument();
    expect(within(rowOf("a")).getByRole("button", { name: "Unsnooze a is wrong" })).toBeInTheDocument();
  });

  it("opens the alarm from the row, and from its words by keyboard, once each", async () => {
    const { opened } = await mount([row("a")]);
    fireEvent.click(rowOf("a"));
    fireEvent.click(within(rowOf("a")).getByRole("button", { name: "a is wrong" }));
    expect(opened).toEqual(["a", "a"]);
    // A button on the row is its own target.
    fireEvent.click(within(rowOf("a")).getByRole("button", { name: /^Snooze/ }));
    expect(opened).toHaveLength(2);
  });

  it("folds what an alarm caused under it, counts it, and opens it in place", async () => {
    const { opened } = await mount([row("port"), row("codec", causedBy("port")), row("fan"), row("display", causedBy("port"))]);
    expect(ids()).toEqual(["port", "fan"]);
    const fold = within(rowOf("port")).getByRole("button", { name: "caused 2 alarms" });
    expect(fold).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(fold);
    expect(ids()).toEqual(["port", "codec", "display", "fan"]);
    expect(fold).toHaveAttribute("aria-expanded", "true");
    expect(document.getElementById(fold.getAttribute("aria-controls")!)).toContainElement(rowOf("codec"));
    expect(rowOf("codec")).toHaveAttribute("data-caused", "true");
    fireEvent.click(fold);
    expect(ids()).toEqual(["port", "fan"]);
    expect(opened).toEqual([]);
  });

  it("says one alarm in the singular", async () => {
    await mount([row("port"), row("codec", causedBy("port"))]);
    expect(within(rowOf("port")).getByRole("button", { name: "caused 1 alarm" })).toBeInTheDocument();
  });

  it("shows a worse severity than the cause's while it is folded away, and only then", async () => {
    await mount([row("port"), row("codec", causedBy("port", { severity: "high" })), row("fan"), row("belt", causedBy("fan", { severity: "info" }))]);
    const worst = within(rowOf("port")).getByTestId("alarm-worse");
    expect(worst).toHaveTextContent("High");
    expect(within(rowOf("fan")).queryByTestId("alarm-worse")).toBeNull();
    fireEvent.click(within(rowOf("port")).getByRole("button", { name: /^caused/ }));
    expect(within(rowOf("port")).queryByTestId("alarm-worse")).toBeNull();
  });

  it("leaves what has cleared out of the severity a fold shows for an open cause", async () => {
    await mount([row("port"), row("codec", causedBy("port", { severity: "high", clearedAt: ago(0) }))]);
    expect(within(rowOf("port")).getByRole("button", { name: "caused 1 alarm" })).toBeInTheDocument();
    expect(within(rowOf("port")).queryByTestId("alarm-worse")).toBeNull();
  });

  it("keeps a group open when the list is read again", async () => {
    const list = () => [row("port"), row("codec", causedBy("port"))];
    const { setAlarms } = await mount(list());
    fireEvent.click(within(rowOf("port")).getByRole("button", { name: /^caused/ }));
    setAlarms(list());
    await Promise.resolve();
    expect(ids()).toEqual(["port", "codec"]);
  });

  it("gives every severity badge the same width", async () => {
    await mount([row("a", { severity: "high" }), row("b", { severity: "disaster" }), row("c", { severity: "info" })]);
    const widths = screen.getAllByTestId("alarm-row").map((r) => r.querySelector<HTMLElement>("[data-severity]")!.style.width);
    expect(widths[0]).not.toBe("");
    expect(new Set(widths).size).toBe(1);
  });

  // #4050: where a page's header used to say "caused by", the row says it, as a
  // name. A cause listed above the row folds it instead, so it says nothing.
  it("names the cause on a row whose cause is not in the list, when asked", async () => {
    await mount([row("codec", causedBy("port", { root: { id: "port", component: "port-1", component_id: uuidFor("port"), component_label: "Main Port", message: "x", raised_at: ago(0) } }))], me(OPERATOR), true);
    const cause = within(rowOf("codec")).getByTestId("alarm-cause");
    expect(cause).toHaveTextContent("Main Port");
    expect(cause.querySelector("a")).toBeNull();
  });

  it("names a service once, when it is both what the alarm is about and its cause (#3756)", async () => {
    const down = row("down", { message: "A service this system needs is down", members: "UCC Platform", caused: true, root: { component: "ucc-1", component_label: "UCC Platform" } as RowAlarm["root"] });
    await mount([down], me(OPERATOR), true);
    expect(within(rowOf("down")).getByTestId("alarm-message").textContent).toBe("A service this system needs is down");
    expect(within(rowOf("down")).getByTestId("alarm-cause")).toHaveTextContent(/^caused by UCC Platform$/);
    expect(within(rowOf("down")).getByTestId("alarm-on").textContent).toBe("down-1");
    cleanup();
    await mount([down]);
    expect(within(rowOf("down")).getByTestId("alarm-members").textContent).toContain("UCC Platform");
  });

  it("names a cause the reader may not open by its component, as plain text", async () => {
    await mount([row("codec", { caused: true, root: { component: "port-1" } as RowAlarm["root"] })], me(OPERATOR), true);
    expect(within(rowOf("codec")).getByTestId("alarm-cause")).toHaveTextContent("port-1");
  });

  it("names no cause on a folded row, or without being asked", async () => {
    await mount([row("port"), row("codec", causedBy("port"))], me(OPERATOR), true);
    fireEvent.click(within(rowOf("port")).getByRole("button", { name: /^caused/ }));
    expect(screen.queryByTestId("alarm-cause")).toBeNull();
    cleanup();
    await mount([row("codec", causedBy("port"))]);
    expect(screen.queryByTestId("alarm-cause")).toBeNull();
  });
});
