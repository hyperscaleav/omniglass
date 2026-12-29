import { afterEach, describe, expect, it, vi } from "vitest";
import { render, waitFor, within } from "../../testing/render";
import { at, result, widgetServer, AMP, DISPLAY } from "../../testing/widget_server";
import type { ViewBinding } from "../../lib/binding";
import PropertyDistribution from "./PropertyDistribution";
import PropertyTimeline from "./PropertyTimeline";

afterEach(() => vi.unstubAllGlobals());

const binding: ViewBinding = { primitive: "property", kind: "component", refs: ["amp", "display"], keys: ["input"], window_seconds: 600 };
const history = () =>
  result({
    metric: undefined,
    property: [{ entity: AMP, key: "input", instance: "", carried_in: "hdmi1", points: [{ ts: at(-200), value: "usbc" }] }],
  });
const change = (entity: string, value: string) => ({ property: [{ entity, key: "input", instance: "", ts: at(1), value }] });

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
  it("names each value's share of the time and the times it took it, per entity", async () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("property-row")).toHaveLength(2));
    const values = within(r.getAllByTestId("property-row")[0]).getAllByTestId("share-entry");
    expect(values.map((v) => v.textContent)).toEqual(["hdmi167%1×", "usbc33%1×"]);
    expect(r.getAllByTestId("property-row")[1].textContent).toContain("No values");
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
  });

  it("say when the selector matched nothing", async () => {
    const s = widgetServer(() => result({ entities: [], metric: [] }));
    const r = render(() => <PropertyTimeline binding={binding} options={{}} hub={s.hub} />);
    expect(r.getByTestId("widget-pending")).toBeTruthy();
    await waitFor(() => expect(r.getByText("No components.")).toBeTruthy());
  });

  it("refuse a binding that is not a property read", () => {
    const s = widgetServer(history);
    const r = render(() => <PropertyDistribution binding={{ ...binding, primitive: "metric" }} options={{}} hub={s.hub} />);
    expect(r.getByRole("alert").textContent).toBe("This widget reads properties only.");
    expect(s.runs).toEqual([]);
  });
});
