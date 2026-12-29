import { afterEach, describe, expect, it, vi } from "vitest";
import { render, waitFor } from "../../testing/render";
import { binding, result, widgetServer, AMP } from "../../testing/widget_server";
import { metricCardOptions } from "../../lib/widget_options";
import MetricCard from "./MetricCard";

afterEach(() => vi.unstubAllGlobals());

const cards = (r: { getAllByTestId: (id: string) => HTMLElement[] }) => r.getAllByTestId("metric-card");
const none = metricCardOptions(undefined);

describe("MetricCard", () => {
  it("shows each entity's current value and unit, with no sparkline unless asked, and updates live", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricCard binding={binding} options={none} hub={s.hub} />);
    await waitFor(() => expect(cards(r).map((c) => c.textContent)).toEqual(["amp41 C", "display85 C"]));
    expect(cards(r)[0].querySelector("[data-testid=sparkline]")).toBeNull();
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.send(AMP, 43, 1);
    await waitFor(() => expect(cards(r)[0].textContent).toBe("amp43 C"));
  });

  it("draws the sparkline when asked", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricCard binding={binding} options={metricCardOptions({ sparkline: true })} hub={s.hub} />);
    await waitFor(() => expect(cards(r)[0].querySelector("[data-testid=sparkline]")).toBeTruthy());
  });

  it("marks a value past a threshold with more than colour", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <MetricCard binding={binding} options={metricCardOptions({ thresholds: [{ value: 80, tone: "error" }] })} hub={s.hub} />);
    await waitFor(() => expect(cards(r)[1].getAttribute("data-tone")).toBe("error"));
    expect(cards(r)[1].querySelector("[role=img]")?.getAttribute("aria-label")).toBe("Above 80 C");
    expect(cards(r)[0].getAttribute("data-tone")).toBeNull();
  });
});
