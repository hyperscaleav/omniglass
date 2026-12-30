import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, waitFor } from "../../testing/render";
import { at, result, widgetServer, AMP } from "../../testing/widget_server";
import type { ViewBinding } from "../../lib/binding";
import EventList from "./EventList";
import LogList from "./LogList";

afterEach(() => vi.unstubAllGlobals());

const logs: ViewBinding = { primitive: "log", kind: "component", refs: ["amp", "display"], window_seconds: 600 };
const events: ViewBinding = { primitive: "event", kind: "component", refs: ["amp"], window_seconds: 600 };
const LONG = "x".repeat(2000);
const line = (id: number, s: number, message = `line ${id}`) => ({ entity: AMP, id, ts: at(s), received_at: at(s), message, severity: "error", source: "syslog" });
const event = (id: number, s: number) => ({ entity: AMP, id, ts: at(s), key: "call-started", message: `event ${id}`, origin: "caught" });
const logHistory = () => result({ metric: undefined, logs: [line(2, -10, LONG), line(1, -20)] });
const eventHistory = () => result({ metric: undefined, events: [event(1, -10)], entities: [{ id: AMP, name: "amp", kind: "component" }] });
const messages = (r: ReturnType<typeof render>) => r.queryAllByTestId("occurrence-message").map((m) => m.textContent);
const sent = (s: ReturnType<typeof widgetServer>) => (s.runs.at(-1) as { bindings: ViewBinding[] }).bindings[0];

describe("LogList", () => {
  it("draws the lines newest first with their owner, and appends live ones at the top", async () => {
    const s = widgetServer(logHistory);
    const r = render(() => <LogList binding={logs} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(2));
    expect(r.getAllByTestId("occurrence-source").map((e) => e.textContent)).toEqual(["amp", "amp"]);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ logs: [line(3, 1)] });
    await waitFor(() => expect(messages(r)[0]).toBe("line 3"));
  });

  it("keeps a 2,000-character message to one line and shows all of it, wrapped, when opened", async () => {
    const s = widgetServer(logHistory);
    const r = render(() => <LogList binding={logs} options={{}} hub={s.hub} />);
    await waitFor(() => expect(messages(r)[0]).toBe(LONG));
    expect(r.getAllByTestId("occurrence-message")[0].className).toContain("truncate");
    fireEvent.click(r.getAllByTestId("occurrence-row")[0].querySelector("button")!);
    const detail = r.getByTestId("occurrence-detail").querySelector("p")!;
    expect(detail.textContent).toBe(LONG);
    expect(detail.className).toContain("[overflow-wrap:anywhere]");
    // A live line must not close the open one.
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ logs: [line(3, 1)] });
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(3));
    expect(r.getByTestId("occurrence-detail").textContent).toContain(LONG);
  });

  it("caps the rows it draws under a burst", async () => {
    const s = widgetServer(logHistory);
    const r = render(() => <LogList binding={{ ...logs, limit: 20 }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ logs: Array.from({ length: 500 }, (_, i) => line(10 + i, i / 1000)) });
    await waitFor(() => expect(messages(r)[0]).toBe("line 509"));
    expect(r.getAllByTestId("occurrence-row")).toHaveLength(20);
    expect(r.getByText("Newest 20")).toBeTruthy();
  });

  it("narrows the server read by severity and by source", async () => {
    const s = widgetServer(logHistory);
    const r = render(() => <LogList binding={logs} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(2));
    expect(r.queryByLabelText("Message contains")).toBeNull();
    fireEvent.change(r.getByLabelText("Severity at least"), { target: { value: "error" } });
    await waitFor(() => expect(sent(s)).toEqual({ ...logs, severity: "error" }));
    await waitFor(() => expect(r.getByLabelText("Source").textContent).toContain("syslog"));
    fireEvent.change(r.getByLabelText("Source"), { target: { value: "syslog" } });
    await waitFor(() => expect(sent(s)).toEqual({ ...logs, severity: "error", source: "syslog" }));
  });

  it("never offers to widen what its binding narrows", async () => {
    const s = widgetServer(logHistory);
    const r = render(() => <LogList binding={{ ...logs, severity: "error", source: "syslog" }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(2));
    const levels = [...r.getByLabelText("Severity at least").querySelectorAll("option")].map((o) => o.value);
    expect(levels).toEqual(["", "emergency", "alert", "critical", "error"]);
    expect(r.queryByLabelText("Source")).toBeNull();
  });
});

describe("EventList", () => {
  it("names a rule without calling it deleted, since the view carries no rule id", async () => {
    const s = widgetServer(() => result({ metric: undefined, events: [{ ...event(1, -10), derived_by_rule: "reachability-lost" }], entities: [{ id: AMP, name: "amp", kind: "component" }] }));
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    const row = await waitFor(() => r.getByTestId("occurrence-row"));
    expect(row.textContent).toContain("by rule reachability-lost");
    expect(row.textContent).not.toContain("(deleted)");
    expect(row.querySelector("a")).toBeNull();
  });

  it("draws events with their key, and appends live ones", async () => {
    const s = widgetServer(eventHistory);
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByTestId("occurrence-badge").textContent).toBe("call-started"));
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ events: [event(2, 1)] });
    await waitFor(() => expect(messages(r)).toEqual(["event 2", "event 1"]));
  });

  it("narrows the server read by key", async () => {
    const s = widgetServer(eventHistory);
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(1));
    expect(r.queryByLabelText("Source")).toBeNull();
    fireEvent.change(r.getByLabelText("Key"), { target: { value: "call-ended" } });
    await waitFor(() => expect(sent(s)).toEqual({ ...events, keys: ["call-ended"] }));
  });

  it("picks among the binding's own keys when it names them", async () => {
    const s = widgetServer(eventHistory);
    const r = render(() => <EventList binding={{ ...events, keys: ["call-started", "call-ended"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(1));
    const key = r.getByLabelText("Key");
    expect([...key.querySelectorAll("option")].map((o) => o.value)).toEqual(["", "call-started", "call-ended"]);
    fireEvent.change(key, { target: { value: "call-ended" } });
    await waitFor(() => expect(sent(s).keys).toEqual(["call-ended"]));
  });

  it("says when there are none, and when the reader cannot see the entity", async () => {
    const none = widgetServer(() => result({ metric: undefined }));
    const r = render(() => <EventList binding={events} options={{}} hub={none.hub} />);
    await waitFor(() => expect(r.getByText("No events.")).toBeTruthy());
    r.unmount();
    const refused = widgetServer(() => ({ status: 404, detail: "component not found" }));
    const r2 = render(() => <EventList binding={{ ...events, refs: ["ghost"] }} options={{}} hub={refused.hub} />);
    await waitFor(() => expect(r2.getByRole("alert").textContent).toContain("You can't see this."));
    expect(r2.queryByLabelText("Key")).toBeNull();
  });

  it("refuses a binding that is not an event read", async () => {
    const s = widgetServer(eventHistory);
    const r = render(() => <EventList binding={logs} options={{}} hub={s.hub} />);
    expect(r.getByRole("alert").textContent).toBe("This widget reads events only.");
    // A read is sent a tick after render: wait before saying none was.
    await new Promise((r) => setTimeout(r, 20));
    expect(s.runs).toEqual([]);
  });
});

describe("a live event row", () => {
  it("is read again soon, so it shows what the stream does not carry", async () => {
    let read = 0;
    const s = widgetServer(() => result({ metric: undefined, entities: [{ id: AMP, name: "amp", kind: "component" }], events: read++ === 0 ? [] : [{ ...event(1, -10), source: "xapi", derived_by_rule: "loud" }] }));
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ events: [event(1, -10)] });
    await waitFor(() => expect(r.getByTestId("occurrence-row")).toBeTruthy());
    const open = () => r.getByTestId("occurrence-row").querySelector("button")!;
    fireEvent.click(open());
    await waitFor(() => expect(open().getAttribute("aria-expanded")).toBe("true"));
    await waitFor(() => expect(r.getByTestId("occurrence-row").textContent).toContain("loud"), { timeout: 4000 });
    expect(read).toBe(2);
    // The row being read stays open as its fields arrive.
    expect(open().getAttribute("aria-expanded")).toBe("true");
  });

  // The re-read waiting for the old filter must not stand in for the new one's.
  it("is read again under a filter picked while a re-read was waiting", async () => {
    const s = widgetServer(eventHistory);
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push({ events: [event(2, -5)] });
    // Landed, so its re-read is waiting.
    await waitFor(() => expect(r.getAllByTestId("occurrence-row")).toHaveLength(2));
    fireEvent.change(r.getByLabelText("Key"), { target: { value: "call-started" } });
    await waitFor(() => expect(s.opened).toHaveLength(2));
    await waitFor(() => expect(sent(s).keys).toEqual(["call-started"]));
    const before = s.runs.length;
    s.push({ events: [event(3, -1)] });
    await waitFor(() => expect(s.runs.length).toBe(before + 1), { timeout: 4000 });
    expect(sent(s).keys).toEqual(["call-started"]);
  });

  it("says the key filter is empty", async () => {
    const s = widgetServer(() => result({ metric: undefined, events: [] }));
    const r = render(() => <EventList binding={events} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByLabelText("Key").getAttribute("placeholder")).toBe("any key"));
  });
});
