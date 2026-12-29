import { afterEach, describe, expect, it, vi } from "vitest";
import { render, waitFor } from "../../testing/render";
import { binding, result, widgetServer, DISPLAY } from "../../testing/widget_server";
import SparklineRow from "./SparklineRow";

afterEach(() => vi.unstubAllGlobals());

const rows = (r: { getAllByTestId: (id: string) => HTMLElement[] }) => r.getAllByTestId("sparkline-entry");

describe("SparklineRow", () => {
  it("draws a row per entity: its name, its line, its latest value, and updates live", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <SparklineRow binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(rows(r).map((e) => e.textContent)).toEqual(["amp41 C", "display85 C"]));
    expect(rows(r).every((e) => e.querySelector("[data-testid=sparkline]"))).toBe(true);
    await waitFor(() => expect(s.opened).toHaveLength(1));
    s.send(DISPLAY, 90, 1);
    await waitFor(() => expect(rows(r)[1].textContent).toContain("90 C"));
  });

  it("an entity with no samples reads as none, never as zero", async () => {
    const s = widgetServer(() => result({ metric: [result().metric![0]] }));
    const r = render(() => <SparklineRow binding={binding} options={{}} hub={s.hub} />);
    await waitFor(() => expect(rows(r)[1].textContent).toBe("displayno samples-"));
  });

  it("names the key on each row when the binding reads more than one", async () => {
    const s = widgetServer(() => result());
    const r = render(() => <SparklineRow binding={{ ...binding, keys: ["temp", "load"] }} options={{}} hub={s.hub} />);
    await waitFor(() => expect(rows(r)).toHaveLength(4));
    expect(rows(r)[0].textContent).toContain("amp · Temperature");
    expect(rows(r)[1].textContent).toContain("amp · load");
  });
});
