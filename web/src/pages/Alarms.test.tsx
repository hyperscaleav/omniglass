import "@testing-library/jest-dom/vitest";
import { describe, it, expect, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "../testing/render";
import { useLocation } from "@solidjs/router";
import Alarms from "./Alarms";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { serve, reply, type Req, type Server, type Table } from "../testing/server";
import { ago, freezeClock } from "../testing/clock";
import { revalidated } from "../lib/read";

// The alarm queue (#2333): the fleet's active alarms as one list. A fake server
// answers the API, so the page is driven as an operator drives it.
const alarm = (over: Record<string, unknown>) => ({
  id: uuidFor(String(over.message)),
  owner_kind: "component",
  component: "cam-1",
  component_id: uuidFor("cam-1"),
  severity: "critical",
  message: "no signal",
  dedup_key: "no-signal",
  raised_at: ago(5 * 60_000),
  active: true,
  acknowledged: false,
  location: "room-1",
  location_path: "hq.room-1",
  above: [{ name: "hq", id: uuidFor("hq") }, { name: "room-1", id: uuidFor("room-1") }],
  systems: ["boardroom"],
  ...over,
});
const seed = [
  alarm({ message: "no signal" }),
  alarm({ message: "fan slow", raised_by_rule: "fan-slow-rule", raised_by_rule_id: uuidFor("fan-slow-rule"), raised_by_rule_kind: "component_event_rule", component: "dsp-1", severity: "warning", location: "room-2", location_path: "hq.room-2", above: [{ name: "hq", id: uuidFor("hq") }, { name: "room-2", id: uuidFor("room-2") }], systems: [] }),
];
const me = (permissions: string[]): Me => ({ user: { id: "p", kind: "person" }, person: { username: "ada" }, permissions, grants: [] });
const OPERATOR = ["component:read", "alarm:acknowledge", "alarm:snooze", "assistant:use"];

let server: Server;
const calls = () => server.calls.map((c) => ({ method: c.method, url: new URL(c.path + c.query, "http://local") }));

// The routes every mount answers: the caller, the severity levels and the three
// reads and writes an alarm row can make, on a component or on a system.
function api(who: Me, list: (req: Req) => unknown, over: Table = {}) {
  const timeline = { component: "dsp-1", alarm_id: "x", entries: [] };
  server = serve({
    "/auth/me": who,
    "/severity-levels": { severity_levels: [] },
    "/endpoints": { endpoints: [] },
    "/drivers": { drivers: [] },
    "/alarms": list,
    "POST /components/{name}/alarms/{id}:acknowledge": alarm({ message: "no signal", acknowledged: true }),
    "POST /components/{name}/alarms/{id}:snooze": {},
    "POST /systems/{name}/alarms/{id}:acknowledge": alarm({ message: "no signal", acknowledged: true }),
    "POST /systems/{name}/alarms/{id}:snooze": {},
    "/components/{name}/alarms/{id}:timeline": timeline,
    // The side panel reads the alarm's own record.
    "/components/{name}/alarms": { alarms: [] },
    "/systems/{name}/alarms": { alarms: [] },
    "/systems/{name}/alarms/{id}:timeline": timeline,
    ...over,
  });
  return server;
}

async function mount(who: Me, at = "/", alarms: unknown[] = seed) {
  const s = api(who, () => ({ alarms }));
  window.history.pushState({}, "", at);
  let search = () => "";
  const Probe = () => {
    const loc = useLocation();
    search = () => loc.search;
    return <Alarms />;
  };
  render(() => (
    <Probe />
  ));
  await s.settle();
  return { search: () => search() };
}
const listReads = () => calls().filter((c) => c.method === "GET" && c.url.pathname === "/alarms");
const rowOf = (message: string) => screen.getAllByTestId("alarm-message").find((m) => m.textContent === message)!.closest<HTMLElement>("[data-testid=alarm-row]")!;
const openPanel = async (message: string) => {
  fireEvent.click(rowOf(message));
  return screen.findByRole("dialog");
};

afterEach(() => {
  window.history.pushState({}, "", "/");
});

// The clock stands still (#3499), so every duration and age below is exact.
freezeClock();

describe("Alarms page", () => {
  it("says what each alarm is on, and the system it is in or else the location", async () => {
    await mount(me(OPERATOR));
    expect(await screen.findByText("no signal")).toBeInTheDocument();
    expect(screen.getByText("fan slow")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "cam-1" })).toHaveAttribute("href", expect.stringContaining(`/components/${uuidFor("cam-1")}`));
    expect(within(rowOf("no signal")).getByTestId("alarm-place")).toHaveTextContent(/^boardroom$/);
    expect(within(rowOf("fan slow")).getByTestId("alarm-place")).toHaveTextContent(/^hq \/ room-2$/);
    expect(within(screen.getByTestId("alarm-head")).getByText("System or location")).toBeInTheDocument();
  });

  // An alarm says every location above it, one the reader may not open as its
  // name alone (#4029, ADR-3888), on the row and in the side panel.
  it("names every location above an alarm, linking only the ones the reader may open", async () => {
    const above = [{ name: "hq", label: "Headquarters" }, { name: "hq-tower", label: "Tower", id: uuidFor("tower") }, { name: "hall" }];
    await mount(me(OPERATOR), "/", [alarm({ message: "no signal", location: undefined, location_path: undefined, systems: [], above })]);
    const cell = within(await waitFor(() => rowOf("no signal"))).getByTestId("alarm-place");
    expect(cell.textContent).toBe("Headquarters / Tower / hall");
    expect(within(cell).getAllByRole("link").map((a) => a.textContent)).toEqual(["Tower"]);
    const panel = await openPanel("no signal");
    const path = within(panel).getByTestId("alarm-location");
    expect(path.textContent).toBe("Headquarters / Tower / hall");
    expect(within(path).getAllByRole("link").map((a) => a.getAttribute("href"))).toEqual([`/locations/${uuidFor("tower")}`]);
  });

  it("says where a system's own alarm is, in the side panel", async () => {
    await mount(me(OPERATOR), "/", [alarm({ message: "no picture", owner_kind: "system", component: "", component_id: "", system: "boardroom", system_id: uuidFor("boardroom"), location: undefined, location_path: undefined, systems: [], above: [{ name: "hq", label: "Headquarters" }, { name: "hall", label: "Hall" }] })]);
    await screen.findByText("no picture");
    expect(within(await openPanel("no picture")).getByTestId("alarm-location").textContent).toBe("Headquarters / Hall");
  });

  it("links an alarm back to the rule that raised it, in the side panel (#2432)", async () => {
    await mount(me(OPERATOR));
    await screen.findByText("fan slow");
    // By the rule's uuid, so a rename since keeps the link (#3329).
    expect(within(await openPanel("fan slow")).getByRole("link", { name: "fan-slow-rule" })).toHaveAttribute("href", `/event-rules?open=${uuidFor("fan-slow-rule")}`);
  });

  it("names no rule for a hand-raised alarm", async () => {
    await mount(me(OPERATOR));
    await screen.findByText("no signal");
    expect(within(await openPanel("no signal")).queryByText(/Raised by/)).toBeNull();
  });

  it("narrows the loaded rows to the rule the address names (#2432)", async () => {
    await mount(me(OPERATOR), "/?state=active&rule=fan-slow-rule");
    await screen.findByText("fan slow");
    expect(screen.queryByText("no signal")).toBeNull();
  });

  it("reads its filter from the address and asks the server for exactly that", async () => {
    await mount(me(OPERATOR), "/?state=active&severity=critical,high&ack=no&location=hq");
    await screen.findByText("no signal");
    const q = listReads()[0].url.searchParams;
    // Each level is its own parameter: the server reads occurrences, not a comma list.
    expect(q.getAll("severity")).toEqual(["critical", "high"]);
    expect(q.get("acknowledged")).toBe("false");
    expect(q.get("location")).toBe("hq");
  });

  it("writes the filter back to the address when a chip goes", async () => {
    const { search } = await mount(me(OPERATOR), "/?state=active&severity=critical&ack=no");
    await screen.findByText("no signal");
    fireEvent.click(screen.getByRole("button", { name: /clear/i }));
    await waitFor(() => expect(search()).not.toContain("severity"));
    expect(search()).not.toContain("ack=");
    expect(search()).toContain("state=active");
  });

  it("offers a viewer the state of each alarm and no actions", async () => {
    await mount(me(["component:read"]));
    await screen.findByText("no signal");
    expect(screen.queryByRole("button", { name: /acknowledge/i })).toBeNull();
    expect(screen.queryByRole("button", { name: /snooze/i })).toBeNull();
    expect(screen.getAllByTestId("alarm-controls").flatMap((c) => [...c.querySelectorAll("button")])).toEqual([]);
  });

  it("acknowledges from the row and reads the queue again", async () => {
    await mount(me(OPERATOR));
    await screen.findByText("no signal");
    const before = listReads().length;
    fireEvent.click(screen.getAllByRole("button", { name: /^Acknowledge/ })[0]);
    await waitFor(() => expect(calls().some((c) => c.method === "POST" && c.url.pathname.endsWith(":acknowledge"))).toBe(true));
    await waitFor(() => expect(listReads().length).toBeGreaterThan(before));
  });

  // #2441: a name is not an address where it is not unique. Two components both
  // named panel-1: every action and the history read must hit the row's uuid.
  describe("two components sharing a name", () => {
    const twins = [
      alarm({ message: "link down", component: "panel-1", component_id: uuidFor("panel-1:a") }),
      alarm({ message: "link flap", component: "panel-1", component_id: uuidFor("panel-1:b") }),
    ];
    const mountTwins = async (fail = false) => {
      // The bare name addresses nothing: it is ambiguous, so the server says 404.
      const byUuid = (ok: (req: Req) => unknown) => (req: Req) =>
        req.params.name === "panel-1" ? reply({ title: "Not Found", detail: "no such component: " + "x".repeat(300) }, 404) : ok(req);
      const s = api(me(OPERATOR), () => ({ alarms: twins }), {
        "POST /components/{name}/alarms/{id}:acknowledge": byUuid(() => (fail ? reply({ title: "Bad", detail: "boom ".repeat(80) }, 500) : { ...twins[1], acknowledged: true })),
        "POST /components/{name}/alarms/{id}:snooze": byUuid(() => (fail ? reply({ title: "Bad", detail: "boom ".repeat(80) }, 500) : { ...twins[1], acknowledged: true })),
        "/components/{name}/alarms": byUuid(() => ({ alarms: twins })),
        "/components/{name}/alarms/{id}:timeline": byUuid(() => ({ component: "panel-1", alarm_id: "x", entries: [] })),
      });
      window.history.pushState({}, "", "/");
      render(() => (
        <Alarms />
      ));
      await s.settle();
    };

    it("acknowledges and snoozes by the row's uuid", async () => {
      await mountTwins();
      await screen.findByText("link flap");
      fireEvent.click(screen.getAllByRole("button", { name: /^Acknowledge/ })[1]);
      await waitFor(() => expect(calls().some((c) => c.method === "POST" && c.url.pathname.includes(`/components/${uuidFor("panel-1:b")}/alarms/`) && c.url.pathname.endsWith(":acknowledge"))).toBe(true));
      fireEvent.click(screen.getAllByRole("button", { name: /^Snooze/ })[1]);
      fireEvent.click(await screen.findByRole("button", { name: "15 minutes" }));
      await waitFor(() => expect(calls().some((c) => c.method === "POST" && c.url.pathname.includes(`/components/${uuidFor("panel-1:b")}/alarms/`) && c.url.pathname.endsWith(":snooze"))).toBe(true));
      expect(calls().some((c) => c.url.pathname.includes("/components/panel-1/"))).toBe(false);
    });

    it("reads the drawer's history by the row's uuid", async () => {
      await mountTwins();
      await screen.findByText("link flap");
      await openPanel("link flap");
      await waitFor(() => expect(calls().some((c) => c.url.pathname.includes(`/components/${uuidFor("panel-1:b")}/alarms/`) && c.url.pathname.endsWith(":timeline"))).toBe(true));
      expect(calls().some((c) => c.url.pathname.includes("/components/panel-1/"))).toBe(false);
    });

    it("shows a failed action as one short line with Retry, never the raw detail", async () => {
      await mountTwins(true);
      await screen.findByText("link flap");
      fireEvent.click(screen.getAllByRole("button", { name: /^Acknowledge/ })[0]);
      const alert = await screen.findByRole("alert");
      expect(alert.textContent).not.toContain("boom boom");
      expect(alert.textContent!.length).toBeLessThan(80);
      expect(within(alert).getByRole("button", { name: "Retry" })).toBeInTheDocument();
    });

    it("shows a failed history read with Retry, not an endless spinner", async () => {
      await mountTwins();
      server.set("/components/{name}/alarms/{id}:timeline", reply({ detail: "down" }, 500));
      await screen.findByText("link flap");
      await openPanel("link flap");
      expect(await screen.findByRole("button", { name: "Retry" })).toBeInTheDocument();
      expect(screen.queryByText("Reading the timeline…")).toBeNull();
    });
  });
});

// #2426: the history. A state filter held in the address, how long ago each
// alarm cleared and how long it lasted, and the same side panel.
describe("Alarms page history (#2426)", () => {
  const RAISED = 3 * 3_600_000;
  const open = alarm({ message: "still dark", raised_at: ago(RAISED), system_ids: [uuidFor("boardroom")], location: "room-1", location_path: "hq.room-1", location_id: uuidFor("room-1") });
  const gone = alarm({
    message: "was dark",
    component: "dsp-1",
    component_id: uuidFor("dsp-1"),
    raised_at: ago(RAISED),
    cleared_at: ago(RAISED - 12 * 60_000),
    active: false,
    acknowledged: true,
    acknowledged_by: "ada",
    systems: [],
  });
  const mountState = async (at: string) => {
    const s = api(me(OPERATOR), (req) => {
      const state = req.query.get("state") ?? "active";
      return { alarms: state === "cleared" ? [gone] : state === "all" ? [open, gone] : [open] };
    });
    window.history.pushState({}, "", at);
    let search = () => "";
    const Probe = () => {
      const loc = useLocation();
      search = () => loc.search;
      return <Alarms />;
    };
    render(() => (
      <Probe />
    ));
    await s.settle();
    return { search: () => search() };
  };

  it("holds the state in the address and reads it from the server", async () => {
    const { search } = await mountState("/");
    await screen.findByText("still dark");
    expect(listReads()[0].url.searchParams.get("state")).toBeNull();
    const group = screen.getByRole("radiogroup", { name: "Alarm state" });
    fireEvent.click(within(group).getByLabelText("Cleared"));
    expect(await screen.findByText("was dark")).toBeInTheDocument();
    expect(search()).toContain("state=cleared");
    expect(listReads().at(-1)!.url.searchParams.get("state")).toBe("cleared");
    expect(screen.queryByText("still dark")).toBeNull();
  });

  it("opens on the state the address names", async () => {
    await mountState("/?state=all");
    await screen.findByText("was dark");
    expect(screen.getByText("still dark")).toBeInTheDocument();
    expect(within(screen.getByRole("radiogroup", { name: "Alarm state" })).getByLabelText("All")).toBeChecked();
  });

  it("shows when a cleared alarm cleared and how long it lasted", async () => {
    await mountState("/?state=cleared");
    await screen.findByText("was dark");
    const row = rowOf("was dark");
    expect(within(row).getByTestId("alarm-duration")).toHaveTextContent("12m");
    expect(within(row).getByTestId("alarm-cleared")).toHaveTextContent(/^3h$/);
    const head = screen.getByTestId("alarm-head");
    expect(within(head).getByRole("button", { name: "Cleared" })).toBeInTheDocument();
    expect(within(head).getByRole("button", { name: "Lasted" })).toBeInTheDocument();
    expect(within(head).queryByText("Raised")).toBeNull();
    // Nothing is left to press on it, and who saw it still shows.
    expect(row.querySelectorAll("button:not([data-testid=alarm-message])")).toHaveLength(0);
    expect(within(row).getAllByRole("img", { name: "Acknowledged by ada" }).length).toBeGreaterThan(0);
  });

  it("says an open alarm's age once, with no second column for how long", async () => {
    await mountState("/");
    await screen.findByText("still dark");
    expect(within(rowOf("still dark")).getByTestId("alarm-raised")).toHaveTextContent(/^3h$/);
    expect(within(rowOf("still dark")).queryByTestId("alarm-duration")).toBeNull();
    expect(within(screen.getByTestId("alarm-head")).queryByText(/Lasted|Cleared/)).toBeNull();
  });

  it("sorts by how long each lasted, the causes with what they caused", async () => {
    const list = [
      { ...gone, id: "short", message: "short one" },
      { ...gone, id: "long", message: "long one", cleared_at: ago(60_000) },
    ];
    await mount(me(OPERATOR), "/?state=cleared", list);
    await screen.findByText("long one");
    const order = () => screen.getAllByTestId("alarm-message").map((m) => m.textContent);
    fireEvent.click(screen.getByRole("button", { name: "Lasted" }));
    expect(order()).toEqual(["short one", "long one"]);
    fireEvent.click(screen.getByRole("button", { name: "Lasted" }));
    expect(order()).toEqual(["long one", "short one"]);
  });

  it("opens a cleared row in the same drawer, with its history and no clear actions", async () => {
    await mountState("/?state=cleared");
    await screen.findByText("was dark");
    const drawer = await openPanel("was dark");
    await waitFor(() => expect(calls().some((c) => c.url.pathname.includes(`/components/${uuidFor("dsp-1")}/alarms/`) && c.url.pathname.endsWith(":timeline"))).toBe(true));
    expect(within(drawer).getByText("Lasted")).toBeInTheDocument();
    expect(within(drawer).getByText("12m")).toBeInTheDocument();
    expect(within(drawer).getByText("Cleared")).toBeInTheDocument();
    expect(within(drawer).queryByRole("button", { name: "Acknowledge" })).toBeNull();
  });

  it("links the system on the row, and the full location in the side panel", async () => {
    await mountState("/?state=all");
    await screen.findByText("still dark");
    expect(within(rowOf("still dark")).getByRole("link", { name: "boardroom" })).toHaveAttribute("href", `/systems/${uuidFor("boardroom")}`);
    const path = within(await openPanel("still dark")).getByTestId("alarm-location");
    expect(path).toHaveTextContent(/^hq \/ room-1$/);
    expect(within(path).getByRole("link", { name: "room-1" })).toHaveAttribute("href", `/locations/${uuidFor("room-1")}`);
  });
});

// A storm reads as one outage (#3102): the switch's alarm counts the alarms
// its outage explains and opens them in place, each naming its root.
describe("Alarms page, a storm", () => {
  const sw = alarm({ message: "switch down", component: "switch-1", component_id: uuidFor("switch-1") });
  const root = { id: sw.id, component: "switch-1", component_id: uuidFor("switch-1"), message: "switch down", raised_at: sw.raised_at };
  const kid = (c: string) => alarm({ message: `${c} unreachable`, component: c, component_id: uuidFor(c), caused: true, root_alarm: root });
  const storm = [kid("display-1"), sw, kid("display-2"), alarm({ message: "fan slow", component: "dsp-1", component_id: uuidFor("dsp-1") })];

  it("folds what an alarm caused under it, counted, and the count line holds them all", async () => {
    await mount(me(OPERATOR), "/", storm);
    const fold = await screen.findByRole("button", { name: "caused 2 alarms" });
    expect(screen.queryByText("display-1 unreachable")).toBeNull();
    expect(screen.getByTestId("alarm-count")).toHaveTextContent("4 active");
    fireEvent.click(fold);
    expect(screen.getAllByTestId("alarm-message").map((m) => m.textContent)).toEqual(["switch down", "display-1 unreachable", "display-2 unreachable", "fan slow"]);
  });

  // The count under the list says how many of them are not rows (#3896).
  it("says how many alarms are folded under a cause, until the cause is opened", async () => {
    await mount(me(OPERATOR), "/", storm);
    const fold = await screen.findByRole("button", { name: "caused 2 alarms" });
    const count = () => screen.getByTestId("alarm-count");
    expect(count()).toHaveTextContent(/^4 active, 2 folded under a cause$/);
    fireEvent.click(fold);
    await waitFor(() => expect(count()).toHaveTextContent(/^4 active$/));
    fireEvent.click(fold);
    await waitFor(() => expect(count()).toHaveTextContent(/^4 active, 2 folded under a cause$/));
  });

  it("names the cause in the side panel, with a link to it", async () => {
    await mount(me(OPERATOR), "/", storm);
    fireEvent.click(await screen.findByRole("button", { name: "caused 2 alarms" }));
    const cause = within(await openPanel("display-1 unreachable")).getByTestId("alarm-root");
    expect(cause).toHaveTextContent(/^switch down on switch-1$/);
    expect(within(cause).getByRole("link", { name: "switch-1" })).toHaveAttribute("href", `/components/${uuidFor("switch-1")}`);
  });

  it("lists an alarm whose cause is not on the page after the rest, and says in its panel it was caused", async () => {
    await mount(me(OPERATOR), "/", [alarm({ message: "decoder dark", component: "dec-1", component_id: uuidFor("dec-1"), caused: true }), sw]);
    await screen.findByText("decoder dark");
    expect(screen.getAllByTestId("alarm-message").map((m) => m.textContent)).toEqual(["switch down", "decoder dark"]);
    expect(within(await openPanel("decoder dark")).getByTestId("alarm-root")).toHaveTextContent("an upstream outage");
  });
});

// A standard rule's evaluation over a system's slots together (#3200): the alarm
// is the system's, with no component, so its row links the system, names its
// slots and members, and its actions go to the system's routes.
describe("Alarms page, a system's alarm", () => {
  const sysAlarm = alarm({
    message: "no picture on the display",
    owner_kind: "system",
    component: "",
    component_id: "",
    system: "boardroom",
    system_id: uuidFor("boardroom"),
    slots: [{ slot: "display", component: "proj-1", component_id: uuidFor("proj-1") }, { slot: "source" }],
    raised_by_rule: "no-picture",
    raised_by_rule_id: uuidFor("no-picture"),
    raised_by_rule_kind: "system_event_rule",
    systems: null,
    location: undefined,
    location_path: undefined,
  });
  const rows = [sysAlarm, alarm({ message: "fan slow", raised_by_rule: "fan-slow-rule", raised_by_rule_kind: "component_event_rule" })];

  it("links the row to its system and says it is a system, never /components//", async () => {
    await mount(me(OPERATOR), "/", rows);
    await screen.findByText("no picture on the display");
    const row = rowOf("no picture on the display\u00a0on proj-1");
    expect(within(row).getByRole("link", { name: "boardroom" })).toHaveAttribute("href", `/systems/${uuidFor("boardroom")}`);
    expect(within(row).getByTestId("alarm-place")).toHaveTextContent(/^system$/);
    for (const a of document.querySelectorAll("a")) expect(a.getAttribute("href") ?? "").not.toContain("/components//");
  });

  it("marks a system alarm and a component alarm with different, labelled icons (#3745)", async () => {
    await mount(me(OPERATOR), "/", rows);
    await screen.findByText("no picture on the display");
    expect(within(rowOf("no picture on the display\u00a0on proj-1")).getByRole("img", { name: "System" })).toBeInTheDocument();
    expect(within(rowOf("fan slow")).getByRole("img", { name: "Component" })).toBeInTheDocument();
  });

  it("opens a system rule on Event rules, its tier in the address (#3329)", async () => {
    await mount(me(OPERATOR), "/", rows);
    await screen.findByText("no picture on the display");
    expect(within(await openPanel("no picture on the display\u00a0on proj-1")).getByRole("link", { name: "no-picture" })).toHaveAttribute("href", `/event-rules?open=${encodeURIComponent(`system:${uuidFor("no-picture")}`)}`);
  });

  it("acknowledges and snoozes a system's alarm on the system's routes", async () => {
    await mount(me(OPERATOR), "/", [sysAlarm]);
    await screen.findByText("no picture on the display");
    fireEvent.click(screen.getByRole("button", { name: /^Acknowledge/ }));
    await waitFor(() => expect(calls().some((c) => c.method === "POST" && c.url.pathname.endsWith(`/systems/${uuidFor("boardroom")}/alarms/${sysAlarm.id}:acknowledge`))).toBe(true));
    expect(calls().some((c) => c.url.pathname.includes("/components//"))).toBe(false);
  });

  it("opens its drawer on the system, with its slots and no component history read", async () => {
    await mount(me(OPERATOR), "/", [sysAlarm]);
    await screen.findByText("no picture on the display");
    const drawer = await openPanel("no picture on the display\u00a0on proj-1");
    expect(within(drawer).getByRole("heading", { name: "no picture on the display" })).toBeInTheDocument();
    expect(within(drawer).getByText("Slots")).toBeInTheDocument();
    expect(within(drawer).getByText("Slots").parentElement).toHaveTextContent(/^Slotsdisplay \(proj-1\)source$/);
    expect(within(drawer).getByText("Raised by system rule")).toBeInTheDocument();
    expect(calls().some((c) => c.url.pathname.includes("/components//"))).toBe(false);
  });

  it("names a system's alarm as the cause by what it says", async () => {
    const root = { id: sysAlarm.id, component: "", component_id: "", message: "routing mismatch", raised_at: sysAlarm.raised_at };
    await mount(me(OPERATOR), "/", [alarm({ message: "decoder dark", caused: true, root_alarm: root })]);
    await screen.findByText("decoder dark");
    expect(within(await openPanel("decoder dark")).getByTestId("alarm-root")).toHaveTextContent(/^routing mismatch$/);
    for (const a of document.querySelectorAll("a")) expect(a.getAttribute("href") ?? "").not.toContain("/components//");
  });

  it("keeps its rows, and a focused button, when the queue is read again (#3394)", async () => {
    await mount(me([...OPERATOR, "command:issue"]));
    await screen.findAllByTestId("alarm-row");
    const row = rowOf("no signal");
    const snooze = within(row).getAllByRole("button").find((b) => /snooze/i.test(b.getAttribute("aria-label") ?? ""))!;
    snooze.focus();
    const reads = listReads().length;
    const catalog = () => calls().filter((c) => ["/endpoints", "/drivers"].includes(c.url.pathname)).length;
    const before = catalog();
    await revalidated();
    await waitFor(() => expect(listReads().length).toBeGreaterThan(reads));
    await server.settle();
    expect(rowOf("no signal")).toBe(row);
    expect(snooze.isConnected).toBe(true);
    expect(document.activeElement).toBe(snooze);
    expect(catalog()).toBe(before);
  });
});
