import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor, within } from "../../testing/render";
import { at, result, widgetServer, AMP, DISPLAY } from "../../testing/widget_server";
import { uuidFor } from "../../lib/testids";
import type { ViewBinding } from "../../lib/binding";
import { factsFor, type ValueFacts } from "../../lib/value_facts";
import PropertyDistribution from "./PropertyDistribution";
import PropertyTimeline from "./PropertyTimeline";
import { distribution } from "../../lib/property_series";

// The console is served under /web, which a navigation has to keep.
vi.hoisted(() => vi.stubEnv("BASE_URL", "/web/"));

afterEach(() => vi.unstubAllGlobals());

const binding: ViewBinding = { primitive: "property", kind: "component", refs: ["amp", "display"], keys: ["input"], window_seconds: 600 };
const history = () =>
  result({
    metric: undefined,
    property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: at(-200), value: "usbc" }] }],
  });
// What an element shows on screen: its text without the words kept for a screen reader.
const shown = (el: Element) => {
  const copy = el.cloneNode(true) as Element;
  copy.querySelectorAll(".sr-only").forEach((n) => n.remove());
  return copy.textContent;
};
const change = (entity: string, value: string) => ({ property: [{ entity, key: "input", instance: "", ts: at(1), value }] });

vi.mock("../../lib/property_series", async (real) => {
  const actual = await real<typeof import("../../lib/property_series")>();
  return { ...actual, distribution: vi.fn(actual.distribution) };
});

describe("PropertyTimeline", () => {
  it("draws a row per entity with its bands and latest value, and updates live", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const [amp, display] = r.getAllByTestId("property-row");
    expect(amp.textContent).toContain("amp");
    expect(amp.textContent).toContain("usbc");
    expect(amp.querySelectorAll("[data-segment]")).toHaveLength(2);
    expect(display.textContent).toContain("No values");
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push(change(AMP, "hdmi1"));
    s.push(change(DISPLAY, "usbc"));
    await waitFor(() => expect(r.getAllByTestId("property-row")[0].querySelectorAll("[data-segment]")).toHaveLength(3));
    await waitFor(() => expect(r.getAllByTestId("property-row")[1].textContent).toContain("usbc"));
  });

  it("keeps a band's element through a live change, so its hover card stays", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const band = r.getAllByTestId("property-row")[0].querySelector("[data-segment]")!;
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push(change(DISPLAY, "usbc"));
    await waitFor(() => expect(r.getAllByTestId("property-row")[1].textContent).toContain("usbc"));
    expect(band.isConnected).toBe(true);
  });

  it("reads the raw changes, never a bucket grid", async () => {
    const s = widgetServer(history);
    render(() => <PropertyTimeline binding={{ ...binding, step_seconds: 60 }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(s.runs).toEqual([{ bindings: [binding] }]));
  });
});

describe("PropertyDistribution", () => {
  it("shows only each value and its share under the bar, per entity", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const values = within(r.getAllByTestId("property-row")[0]).getAllByTestId("share-entry");
    expect(values.map(shown)).toEqual(["hdmi167%", "usbc33%"]);
    // One stacked bar for the row, not a bar for each value.
    expect(r.getAllByTestId("property-row")[0].querySelectorAll(".og-statestrip > div > div > div")).toHaveLength(2);
    expect(r.getAllByTestId("property-row")[0].querySelectorAll(".og-statestrip")).toHaveLength(1);
    expect(r.getAllByTestId("property-row")[1].textContent).toContain("No values");
  });

  it("says how many times and when on the value's hover, to the keyboard and a screen reader", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const [first] = within(r.getAllByTestId("property-row")[0]).getAllByTestId("share-entry");
    expect(first.querySelector(".sr-only")!.textContent).toBe(", 1 time, last 3m ago");
    const trigger = first.querySelector<HTMLElement>("[tabindex='0']")!;
    trigger.focus();
    await waitFor(() => expect(screen.getByRole("tooltip").textContent).toBe("1 time, last 3m ago"));
  });

  it("keeps a value's entry, and the focus on it, through a live change", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const entry = within(r.getAllByTestId("property-row")[0]).getAllByTestId("share-entry")[1];
    const trigger = entry.querySelector<HTMLElement>("[tabindex='0']")!;
    trigger.focus();
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.push(change(AMP, "usbc"));
    s.push(change(DISPLAY, "usbc"));
    await waitFor(() => expect(r.getAllByTestId("property-row")[1].textContent).toContain("usbc"));
    expect(entry.isConnected).toBe(true);
    expect(document.activeElement).toBe(trigger);
  });

  it("leaves a value under 1% out of the list, and names it from the bar", async () => {
    const brief = () =>
      result({
        metric: undefined,
        property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: at(-200), value: "usbc" }, { ts: at(-199), value: "hdmi1" }] }],
      });
    const s = widgetServer(brief);
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const row = r.getAllByTestId("property-row")[0];
    expect(within(row).getAllByTestId("share-entry").map(shown)).toEqual(["hdmi1>99%"]);
    expect(row.textContent).not.toContain("+1");
    const bar = within(row).getByRole("img");
    expect(bar.getAttribute("aria-label")).toBe("hdmi1 >99%, 2 times, now; usbc under 1%, 1 time, last 3m ago");
    // Its slice is wide enough to see and to hit.
    const slices = [...bar.querySelectorAll(".og-statestrip > div > div > div")];
    expect(slices.filter((el) => el.classList.contains("min-w-2"))).toHaveLength(1);
    bar.focus();
    await waitFor(() => expect(screen.getByRole("tooltip").textContent).toContain("usbc under 1%, 1 time, last 3m ago"));
  });

  // Each widened slice takes room from the rest, so many of them share one.
  it("folds many values under 1% into one slice, so the long ones keep their room", async () => {
    vi.mocked(distribution).mockClear();
    const points = Array.from({ length: 20 }, (_, i) => ({ ts: at(-200 + i / 20), value: `v${i}` }));
    const s = widgetServer(() =>
      result({ metric: undefined, property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [...points, { ts: at(-199), value: "hdmi1" }] }] }),
    );
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const bar = within(r.getAllByTestId("property-row")[0]).getByRole("img");
    const slices = [...bar.querySelectorAll(".og-statestrip > div > div > div")];
    expect(slices).toHaveLength(2);
    expect(slices.filter((el) => el.classList.contains("min-w-2"))).toHaveLength(1);
    expect(bar.getAttribute("aria-label")).toContain("v19 under 1%");
    // Worked out per row, never per value: many values must not stall the page.
    expect(vi.mocked(distribution).mock.calls.length).toBeLessThan(10);
  });

  it("says now only for a range that reaches the present", async () => {
    // The server answers for the range asked, and says what time it is.
    const s = widgetServer(() => ({ ...history(), to: at(-100), now: at(0) }));
    const r = render(() => <PropertyDistribution binding={{ ...binding, to: at(-100) }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const bar = within(r.getAllByTestId("property-row")[0]).getByRole("img");
    expect(bar.getAttribute("aria-label")).not.toContain("now");
    expect(bar.getAttribute("aria-label")).toMatch(/usbc \d+%, 1 time, last 2m ago/);
  });
});

describe("the property widgets' faces", () => {
  it("say what they cannot show, without saying whether it exists", async () => {
    const s = widgetServer(() => ({ status: 404, detail: "component not found" }));
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("You can't see this. It may not exist, or you may not have access."));
  });

  it("show a failed read with Retry", async () => {
    const s = widgetServer(() => ({ status: 503, detail: "view snapshot busy; retry" }));
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("button", { name: "Retry" })).toBeTruthy());
    expect(r.getByRole("alert").textContent).toBe("Couldn't load this.Retry");
  });

  it("say a setting is wrong in plain words", async () => {
    const s = widgetServer(() => ({ status: 422, detail: "validation failed: bindings[0].window_seconds: expected number >= 1" }));
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toBe("This widget's settings are not valid."));
  });

  it("say when the selector matched nothing", async () => {
    const s = widgetServer(() => result({ entities: [], metric: [] }));
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    expect(r.getByTestId("widget-pending")).toBeTruthy();
    await waitFor(() => expect(r.getByText("No components.")).toBeTruthy());
  });

  it("refuse a binding that is not a property read", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={{ ...binding, primitive: "metric" }} options={{}} hub={s.hub} />);
    expect(r.getByRole("alert").textContent).toBe("This widget reads properties only.");
    // A read is sent a tick after render: wait before saying none was.
    await new Promise((r) => setTimeout(r, 20));
    expect(s.runs).toEqual([]);
  });
});

// The reads behind a row's last seen time and its menu.
const facts = (url: string) => {
  if (url.includes("/auth/me")) return { permissions: [], fleet_permissions: [], grants: [], user: { id: "u", kind: "human" }, read_only: false };
  if (url.includes("/reachability")) return { endpoints: [{ endpoint: "tcp", transport: "tcp", last_seen: at(-120), layers: [], history: [] }, { endpoint: "ssh", transport: "ssh", layers: [], history: [] }] };
  if (url.includes("/instances")) return { keys: [] };
  if (url.includes("/properties") && !url.includes("/property-types")) {
    return { properties: [{ property_type_name: "input", property_type_id: "p", data_type: "string", label: "Input", value: "usbc", observed_at: at(-60), value_origin: { kind: "polled", label: "snmp", summary: "Read by the system poll." }, is_set: false, from_contract: true, required: false }] };
  }
  return undefined;
};

describe("a property row", () => {
  it("says when it was last seen and offers its source and history", async () => {
    const s = widgetServer(history, facts);
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")[0].textContent).toContain("seen 1m ago"));
    const seen = within(r.getAllByTestId("property-row")[0]).getByTestId("property-seen");
    expect(shown(seen)).toBe("1m");
    expect(seen.querySelector("svg")).toBeTruthy();
    seen.querySelector<HTMLElement>("[tabindex='0']")!.focus();
    await waitFor(() => expect(screen.getByRole("tooltip").textContent).toBe("seen 1m ago"));
    fireEvent.keyDown(within(r.getAllByTestId("property-row")[0]).getByRole("button", { name: /Actions for amp/ }), { key: "Enter" });
    const source = await screen.findByTestId("menu-source");
    expect(screen.getByTestId("menu-history")).toBeTruthy();
    source.focus();
    fireEvent.keyDown(source, { key: "Enter" });
    await waitFor(() => expect(screen.getByTestId("menu-detail").textContent).toContain("Read by the system poll."));
  });

  it("groups a device's instances under its name", async () => {
    const two = () => result({ metric: undefined, property: ["ssh", "tcp"].map((instance) => ({ entity: AMP, key: "input", instance, carried_in: "hdmi1", points: [] })) });
    const s = widgetServer(two, facts);
    const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row").length).toBeGreaterThan(1));
    expect(r.getAllByTestId("property-group")[0].textContent).toBe("amp");
    const names = r.getAllByTestId("property-name").map((n) => n.textContent);
    expect(names.slice(0, 2)).toEqual(["ssh", "tcp"]);
    await waitFor(() => expect(r.getAllByTestId("property-row")[1].textContent).toContain("seen 2m ago"));
  });
});

it("names a key once above its instances, and never says a value was seen in the future", async () => {
  const rows = () =>
    result({
      metric: undefined,
      entities: [{ id: AMP, name: "amp", kind: "component" }],
      property: [
        ...["ssh", "tcp"].map((instance) => ({ entity: AMP, key: "input", instance, carried_in: "hdmi1", points: [] })),
        { entity: AMP, key: "mode", instance: "", carried_in: "a", points: [] },
      ],
    });
  const later = (url: string) => (url.includes("/reachability") ? { endpoints: [{ endpoint: "tcp", transport: "tcp", last_seen: at(30), layers: [], history: [] }] } : facts(url));
  const s = widgetServer(rows, later);
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"], keys: ["input", "mode"] }} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(3));
  expect(r.getAllByTestId("property-key").map((n) => n.textContent)).toEqual(["Input"]);
  expect(r.getAllByTestId("property-name").map((n) => n.textContent)).toEqual(["ssh", "tcp", "mode"]);
  await waitFor(() => expect(r.getAllByTestId("property-row")[1].textContent).toContain("seen 0s ago"));
});

it("takes a value's own observed time over its endpoint's, so a stale value is not shown as fresh", () => {
  const facts = {
    items: [{ key: "input", instance: "tcp", observed: { at: at(-300) } }],
    endpoints: [{ endpoint: "tcp", transport: "tcp", last_seen: at(-5), layers: [], history: [] }],
  } as unknown as ValueFacts;
  expect(factsFor(facts, "input", "tcp").seen).toBe(at(-300));
  // A value the Telemetry list does not hold, such as a session state, has only its endpoint's.
  expect(factsFor(facts, "session-state", "tcp").seen).toBe(at(-5));
});

it("reads and follows a bounded number of devices, and any other when asked", async () => {
  const ids = Array.from({ length: 100 }, (_, i) => uuidFor(`amp-${i}`));
  const many = () =>
    result({
      metric: undefined,
      entities: ids.map((id, i) => ({ id, name: `amp-${i}`, kind: "component" })),
      property: ids.map((entity) => ({ entity, key: "input", instance: "", carried_in: "hdmi1", points: [] })),
    });
  const reads: string[] = [];
  // The facts follow the app's one hub, so its watch requests are read here.
  const watched: string[] = [];
  const counted = (url: string) => {
    if (url.includes("/views:watch")) {
      watched.push(url);
      return {};
    }
    const own = facts(url);
    if (/\/components\/[^/]+\/(properties|instances|reachability)/.test(url)) reads.push(url);
    return own;
  };
  const s = widgetServer(many, counted);
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ids.map((_, i) => `amp-${i}`) }} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(100));
  const topics = () =>
    new Set(watched.flatMap((u) => (new URL(u, "http://x").searchParams.get("topics") ?? "").split(",")).filter((t) => ids.some((id) => t === `component:${id}`)));
  // Eight devices, three reads and one topic each, and no more.
  await waitFor(() => expect(reads).toHaveLength(24));
  await waitFor(() => expect(topics().size).toBe(8));
  const before = reads.length;
  const last = r.getAllByTestId("property-row")[99];
  const ask = within(last).getByRole("button", { name: "Show age and history" });
  ask.focus();
  await waitFor(() => expect(last.textContent).toContain("seen "));
  expect(document.activeElement).toBe(ask);
  expect(reads.length - before).toBe(3);
  expect(topics().size).toBe(8);
});

it("keeps the focus where it was when a device read on demand has no age", async () => {
  const ids = Array.from({ length: 10 }, (_, i) => uuidFor(`amp-${i}`));
  // The last device has never reported.
  const many = () =>
    result({
      metric: undefined,
      entities: ids.map((id, i) => ({ id, name: `amp-${i}`, kind: "component" })),
      property: ids.slice(0, 9).map((entity) => ({ entity, key: "input", instance: "", carried_in: "hdmi1", points: [] })),
    });
  const none = (url: string) => (url.includes("/properties") && !url.includes("/property-types") ? { properties: [] } : facts(url));
  const s = widgetServer(many, none);
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ids.map((_, i) => `amp-${i}`) }} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(10));
  expect(within(r.getAllByTestId("property-row")[9]).queryByRole("button", { name: "Show age and history" })).toBeNull();
  const ask = within(r.getAllByTestId("property-row")[8]).getByRole("button", { name: "Show age and history" });
  ask.focus();
  await waitFor(() => expect(ask.textContent).toBe("No age to show"));
  expect(document.activeElement).toBe(ask);
});

it("gives every timeline bar one time axis: one grid for all rows, indented by the name alone", async () => {
  const mixed = () =>
    result({
      metric: undefined,
      property: [
        { entity: AMP, key: "input", instance: "1", carried_in: "on", points: [] },
        { entity: AMP, key: "input", instance: "2", carried_in: "a-very-long-value-that-wraps", points: [] },
        { entity: DISPLAY, key: "input", instance: "", carried_in: "hdmi1", points: [] },
      ],
    });
  const s = widgetServer(mixed, facts);
  const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(3));
  const rows = r.getAllByTestId("property-row");
  // One template, with no column sized by what a row happens to say.
  expect(new Set(rows.map((row) => row.className)).size).toBe(1);
  const template = rows[0].className.match(/@lg:grid-cols-\S+/)![0];
  expect(template).not.toContain("auto");
  // Nothing around a row is indented; the name inside it is.
  for (const row of rows) for (let el = row.parentElement; el && el !== r.container; el = el.parentElement) expect(el.className).not.toMatch(/(^| )pl-/);
  expect(within(rows[0]).getByTestId("property-name").className).toContain("pl-3");
  expect(within(rows[2]).getByTestId("property-name").className).not.toContain("pl-");
  // The axis labels sit in the bars' column of the same grid.
  const axis = r.getByTestId("property-axis");
  expect(axis.className).toContain(template);
  expect(axis.firstElementChild!.className).toContain("@lg:col-start-2");
});

it("opens History by the device's id, so two devices of one name stay apart", async () => {
  const twins = () =>
    result({
      metric: undefined,
      entities: [AMP, DISPLAY].map((id) => ({ id, name: "amp", kind: "component" })),
      property: [{ entity: AMP, key: "input", instance: "", carried_in: "usbc", points: [] }],
    });
  const s = widgetServer(twins, facts);
  window.history.pushState({}, "", "/web/");
  const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />, { base: "/web" });
  await waitFor(() => expect(r.getAllByTestId("property-row")[0].textContent).toContain("seen 1m ago"));
  fireEvent.keyDown(within(r.getAllByTestId("property-row")[0]).getByRole("button", { name: /Actions for amp/ }), { key: "Enter" });
  const history = await screen.findByTestId("menu-history");
  history.focus();
  fireEvent.keyDown(history, { key: "Enter" });
  await waitFor(() => expect(window.location.pathname).toBe(`/web/components/${AMP}`));
});

// The classes that fill each row's bar, by the row's name.
const fills = (r: ReturnType<typeof render>) =>
  r.getAllByTestId("property-row").map((row) => [...row.querySelectorAll(".og-statestrip > div > div > div")].map((e) => e.className.match(/bg-\S+/)?.[0]));

it("gives a value held all window one colour in both widgets", async () => {
  const held = () =>
    result({
      metric: undefined,
      entities: [{ id: AMP, name: "amp", kind: "component" }],
      property: [
        { entity: AMP, key: "session-state", instance: "telnet", carried_in: "rejected", points: [] },
        { entity: AMP, key: "call-state", instance: "", carried_in: "idle", points: [] },
      ],
    });
  const b = { ...binding, refs: ["amp"], keys: ["session-state", "call-state"] };
  const t = render(() => <PropertyTimeline binding={b} options={{}} hub={widgetServer(held, facts).hub} />);
  await waitFor(() => expect(t.getAllByTestId("property-row")).toHaveLength(2));
  const d = render(() => <PropertyDistribution binding={b} options={{}} hub={widgetServer(held, facts).hub} />);
  await waitFor(() => expect(d.getAllByTestId("property-row")).toHaveLength(2));
  expect(fills(t)).toEqual(fills(d));
  expect(fills(t)[0]).toEqual(["bg-[var(--og-fill-rejected)]"]);
});

it("keeps a key with no instance outside another key's rows", async () => {
  const rows = () =>
    result({
      metric: undefined,
      entities: [{ id: AMP, name: "amp", kind: "component" }],
      property: [
        { entity: AMP, key: "input", instance: "tcp", carried_in: "hdmi1", points: [] },
        { entity: AMP, key: "mode", instance: "", carried_in: "a", points: [] },
      ],
    });
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"], keys: ["input", "mode"] }} options={{}} hub={widgetServer(rows, facts).hub} />);
  await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
  const groups = r.getAllByTestId("property-key-group");
  expect(groups).toHaveLength(1);
  expect(within(groups[0]).getAllByTestId("property-name").map((n) => n.textContent)).toEqual(["tcp"]);
});

it("offers History on a probe's result, with its own observed time", async () => {
  const probed = () => result({ metric: undefined, entities: [{ id: AMP, name: "amp", kind: "component" }], property: [{ entity: AMP, key: "icmp-reachable", instance: "snmp", carried_in: "up", points: [] }] });
  const own = (url: string) =>
    url.includes("/reachability")
      ? { endpoints: [{ endpoint: "snmp", transport: "snmp", last_seen: at(-600), layers: [{ check: "icmp-reachable", observed: true, value: true, ts: at(-600), observed_at: at(-60) }], history: [] }] }
      : facts(url);
  const s = widgetServer(probed, own);
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"], keys: ["icmp-reachable"] }} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getByTestId("property-row").textContent).toContain("seen 1m ago"));
  fireEvent.keyDown(within(r.getByTestId("property-row")).getByRole("button", { name: /Actions for amp/ }), { key: "Enter" });
  expect(await screen.findByTestId("menu-history")).toBeTruthy();
});

it("folds more changes than a bar can show into one band that says how many", async () => {
  const points = Array.from({ length: 500 }, (_, i) => ({ ts: at(-500 + i), value: i % 2 ? "hdmi1" : "usbc" }));
  const flapping = () => result({ metric: undefined, entities: [{ id: AMP, name: "amp", kind: "component" }], property: [{ entity: AMP, key: "input", instance: "", carried_in: "usbc", points }] });
  const s = widgetServer(flapping, facts);
  const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"] }} options={{}} hub={s.hub} />);
  await waitFor(() => expect(r.getByTestId("property-row")).toBeTruthy());
  const segments = [...r.getByTestId("property-row").querySelectorAll("[data-segment]")];
  expect(segments).toHaveLength(1);
  expect(segments[0].getAttribute("data-segment")).toMatch(/^\d+ changes in range$/);
});

// A property may report the empty string, which is a value and not a gap.
it("draws an empty value as a value, beside the gaps and the shared slice", async () => {
  const brief = Array.from({ length: 20 }, (_, i) => ({ ts: at(-200 + i / 20), value: `v${i}` }));
  const answer = (points: { ts: string; value: string }[]) => () =>
    result({ metric: undefined, entities: [{ id: AMP, name: "amp", kind: "component" }], property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points }] });
  const slices = (r: ReturnType<typeof render>) => [...r.getByTestId("property-row").querySelectorAll(".og-statestrip > div > div > div")];
  const one = { ...binding, refs: ["amp"] };
  // Few changes on the timeline, or it folds them into one band.
  const held = [{ ts: at(-300), value: "" }, { ts: at(-199), value: "hdmi1" }];

  const timeline = render(() => <PropertyTimeline binding={one} options={{}} hub={widgetServer(answer(held), facts).hub} />);
  await waitFor(() => expect(timeline.getByTestId("property-row")).toBeTruthy());
  expect(slices(timeline).filter((el) => el.hasAttribute("data-segment")).length).toBeGreaterThan(1);
  expect(slices(timeline).filter((el) => el.hasAttribute("data-segment") && el.classList.contains("bg-transparent"))).toEqual([]);
  timeline.unmount();

  const share = render(() => <PropertyDistribution binding={{ ...one, window_seconds: 900 }} options={{}} hub={widgetServer(answer([held[0], ...brief, held[1]]), facts).hub} />);
  await waitFor(() => expect(share.getByTestId("property-row")).toBeTruthy());
  const hatched = slices(share).filter((el) => el.className.includes("repeating-linear-gradient"));
  expect(hatched).toHaveLength(1);
  expect(slices(share)).toHaveLength(3);
});

// openWatch is a stream that says where it stands and then what the test sends.
function openWatch() {
  let out: ReadableStreamDefaultController<Uint8Array> | undefined;
  const say = (event: string, data: unknown) => out!.enqueue(new TextEncoder().encode(`event: ${event}\ndata: ${JSON.stringify(data)}\n\n`));
  const open = () =>
    new Response(new ReadableStream<Uint8Array>({ start: (c) => { out = c; say("mark", { cursor: "boot.1" }); } }), { status: 200, headers: { "content-type": "text/event-stream" } });
  return { open, say };
}

// #4433: the value is checked again and is the same, so nothing is stored and
// its component:<id> topic is not named. The stream says it was checked, the
// row reads its time again, and when the checks stop the age grows.
it("keeps the age fresh while a value is checked, and lets it grow when the checks stop", async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true });
  try {
    let checkedAt = -5;
    const checked = (url: string) =>
      url.includes("/properties") && !url.includes("/property-types")
        ? { properties: [{ property_type_name: "input", property_type_id: "p", data_type: "string", label: "Input", value: "usbc", observed_at: at(checkedAt), is_set: false, from_contract: true, required: false }] }
        : facts(url);
    const s = widgetServer(history, checked);
    const watch = openWatch();
    const asked: string[] = [];
    const fetched = globalThis.fetch;
    vi.stubGlobal("fetch", (req: Request) => {
      if (!req.url.includes("/views:watch")) return fetched(req);
      asked.push(new URL(req.url).searchParams.get("observed") ?? "");
      return Promise.resolve(watch.open());
    });
    const r = render(() => <PropertyTimeline binding={{ ...binding, refs: ["amp"] }} options={{}} hub={s.hub} />);
    const row = () => r.getAllByTestId("property-row")[0].textContent;
    await vi.waitFor(() => expect(row()).toContain("seen 5s ago"));
    // A stream that has just opened reads once more; let that pass first.
    await vi.advanceTimersByTimeAsync(5_000);
    const topics = asked.at(-1)!.split(",").filter(Boolean);
    expect(topics.length).toBeGreaterThan(0);

    checkedAt = 595;
    await vi.advanceTimersByTimeAsync(600_000);
    for (const topic of topics) watch.say("observed", { topic, kind: "component", id: topic.split(":")[1] });
    await vi.waitFor(() => expect(row()).toMatch(/seen \d+s ago/));

    // Nothing checks it now: the age counts from the last check.
    await vi.advanceTimersByTimeAsync(600_000);
    expect(row()).toContain("seen 10m ago");
  } finally {
    vi.useRealTimers();
  }
});
