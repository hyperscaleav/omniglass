import { afterEach, describe, expect, it, vi } from "vitest";
import { render, waitFor } from "../../testing/render";
import { binding, result, widgetServer, AMP } from "../../testing/widget_server";
import MetricChart from "./MetricChart";

afterEach(() => vi.unstubAllGlobals());

describe("MetricChart", () => {
  it("draws one line per entity and names each with its latest value", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricChart binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByTestId("timeseries-chart").querySelectorAll("path[data-testid=chart-line]")).toHaveLength(2));
    await waitFor(() => expect(r.getAllByTestId("legend-entry").map((e) => e.textContent)).toEqual(["amp41 C", "display85 C"]));
    expect(s.runs).toEqual([{ bindings: [binding] }]);
  });

  it("updates live", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricChart binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.send(AMP, 47, 1);
    await waitFor(() => expect(r.getAllByTestId("legend-entry")[0].textContent).toContain("47 C"));
  });

  it("draws one plot per key, so two units never share an axis", async () => {
    const s = widgetServer(() => result({ metric: [...result().metric!, { entity: AMP, key: "load", instance: "", points: [{ ts: result().to, value: 3 }] }] }));
    const r = render(() => <MetricChart binding={{ ...binding, keys: ["temp", "load"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getAllByTestId("metric-plot").map((p) => p.getAttribute("data-key"))).toEqual(["temp", "load"]));
  });

  it("says what it cannot show: a refused or unseen entity, without saying which", async () => {
    for (const status of [403, 404]) {
      const s = widgetServer(() => ({ status, detail: "component not found" }));
      const r = render(() => <MetricChart binding={{ ...binding, refs: [`x${status}`] }} options={{}} hub={s.hub} />);
      await waitFor(() => expect(r.getByRole("alert").textContent).toBe("You can't see this. It may not exist, or you may not have access."));
      r.unmount();
    }
  });

  it("shows a failed read with Retry, and reads again on it", async () => {
    let fail = true;
    const s = widgetServer(() => (fail ? { status: 503, detail: "view snapshot busy; retry" } : result()));
    const r = render(() => <MetricChart binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(r.getByRole("alert").textContent).toContain("Couldn't load this."));
    fail = false;
    r.getByRole("button", { name: "Retry" }).click();
    await waitFor(() => expect(r.getByTestId("timeseries-chart")).toBeTruthy());
  });

  it("holds its place while loading, and says when the selector matched nothing", async () => {
    const s = widgetServer(() => result({ entities: [], metric: [] }));
    const r = render(() => <MetricChart binding={binding} options={{}} hub={s.hub} />);
    expect(r.getByTestId("widget-pending")).toBeTruthy();
    await waitFor(() => expect(r.getByText("No components.")).toBeTruthy());
  });

  it("refuses a binding that is not a metric read", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricChart binding={{ primitive: "log", kind: "component", window_seconds: 60 }} options={{}} hub={s.hub} />);
    expect(r.getByRole("alert").textContent).toBe("This widget reads metrics only.");
    // A read is sent a tick after render: wait before saying none was.
    await new Promise((r) => setTimeout(r, 20));
    expect(s.runs).toEqual([]);
  });
});
